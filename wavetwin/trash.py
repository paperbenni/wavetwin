"""Atomic quarantine moves and restores on the library filesystem.

Moves happen on the same filesystem so each rename is atomic. Every failure,
including cross-device errors or database recording errors, rolls back all
already-moved files and removes empty folders created for the batch.
"""

from __future__ import annotations

import contextlib
import json
import os
import re
import secrets
import stat
from collections.abc import Callable, Sequence
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from wavetwin.domain import (
    PathSafetyError,
    RestoreConflictError,
    RestoreError,
    TrashBatch,
    TrashEntry,
    TrashError,
)
from wavetwin.paths import (
    inspect_file_under_root,
    relative_path_for,
    safe_target_under,
    validate_relative_path,
)

_BATCH_ID_PATTERN = re.compile(r"[0-9A-Za-z][0-9A-Za-z._-]*")


def move_path(source: Path, destination: Path) -> None:
    """Move one path with an atomic same-filesystem rename.

    Kept as a module-level function so tests can simulate move failures.
    """
    os.rename(source, destination)


def new_batch_name(now: datetime | None = None) -> str:
    """Return a timestamped batch folder name with a random suffix."""
    moment = now or datetime.now(UTC)
    if moment.tzinfo is None:
        moment = moment.replace(tzinfo=UTC)
    return f"{moment.astimezone(UTC).strftime('%Y%m%dT%H%M%SZ')}-{secrets.token_hex(4)}"


def _validate_batch_id(batch_id: str) -> None:
    if (
        not batch_id
        or not _BATCH_ID_PATTERN.fullmatch(batch_id)
        or ".." in batch_id
        or "/" in batch_id
        or "\\" in batch_id
    ):
        raise PathSafetyError(f"Invalid batch id: {batch_id}")


def _ensure_real_directory(path: Path, description: str) -> None:
    """Create a directory if missing and refuse symlinks or non-folders."""
    try:
        info = os.lstat(path)
    except FileNotFoundError:
        try:
            os.mkdir(path)
        except FileExistsError:
            info = os.lstat(path)
        else:
            return
    except OSError as exc:
        raise TrashError(f"Cannot inspect {description}: {exc.strerror or exc}") from exc
    if stat.S_ISLNK(info.st_mode):
        raise TrashError(f"Refusing symlink for {description}: {path}")
    if not stat.S_ISDIR(info.st_mode):
        raise TrashError(f"{description} is not a regular folder: {path}")


def trash_root_for(root: Path) -> Path:
    """Return the quarantine root under the resolved library root."""
    return Path(root) / ".wavetwin" / "trash"


def _ensure_trash_root(root: Path) -> Path:
    root = Path(root)
    _ensure_real_directory(root / ".wavetwin", "quarantine folder")
    trash_root = root / ".wavetwin" / "trash"
    _ensure_real_directory(trash_root, "quarantine folder")
    return trash_root


def _cleanup_empty_tree(path: Path) -> None:
    """Remove empty folders below path, leaving any content untouched."""
    if not os.path.lexists(path):
        return
    try:
        info = os.lstat(path)
    except OSError:
        return
    if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
        return
    for dirpath, _dirnames, filenames in os.walk(path, topdown=False, followlinks=False):
        if filenames:
            continue
        with contextlib.suppress(OSError):
            os.rmdir(dirpath)


def _write_manifest(batch_dir: Path, manifest: dict[str, Any]) -> Path:
    manifest_path = batch_dir / "manifest.json"
    temporary = batch_dir / ".manifest.json.tmp"
    payload = json.dumps(manifest, indent=2, sort_keys=False) + "\n"
    try:
        with open(temporary, "w", encoding="utf-8") as handle:
            handle.write(payload)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary, manifest_path)
    except OSError as exc:
        with contextlib.suppress(OSError):
            temporary.unlink(missing_ok=True)
        raise TrashError(f"Could not write quarantine manifest: {exc.strerror or exc}") from exc
    return manifest_path


def _rollback_moves(moved: Sequence[tuple[Path, Path]], created_dirs: Sequence[Path]) -> list[str]:
    errors: list[str] = []
    for source, destination in reversed(moved):
        try:
            move_path(destination, source)
        except OSError as exc:
            errors.append(f"Could not move {destination} back to {source}: {exc.strerror or exc}")
    for directory in reversed(created_dirs):
        with contextlib.suppress(OSError):
            os.rmdir(directory)
    return errors


def build_manifest(
    *,
    batch_id: str,
    created_at: str,
    library_root: str,
    keepers: Sequence[dict[str, Any]],
    entries: Sequence[TrashEntry],
) -> dict[str, Any]:
    """Build the JSON-serializable manifest stored inside every batch folder."""
    return {
        "version": 1,
        "batch_id": batch_id,
        "created_at": created_at,
        "library_root": library_root,
        "keepers": list(keepers),
        "entries": [
            {
                "track_id": entry.original_track_id,
                "original_path": entry.original_path,
                "relative_path": entry.relative_path,
                "filename": entry.filename,
                "size": entry.size,
                "mtime": entry.mtime,
                "duration": entry.duration,
                "fingerprint": list(entry.fingerprint),
                "bitrate": entry.bitrate,
                "sample_rate": entry.sample_rate,
                "codec": entry.codec,
                "title": entry.title,
                "artist": entry.artist,
                "album": entry.album,
            }
            for entry in entries
        ],
    }


def quarantine_batch(
    root: Path,
    batch_id: str,
    entries: Sequence[TrashEntry],
    manifest: dict[str, Any],
    commit: Callable[[], None],
) -> Path:
    """Move entries into a fresh quarantine batch and commit the database change.

    Preflight validates every source before any move. On any error all moved
    files are put back and the freshly created batch folder is cleaned up.
    """
    root = Path(root)
    _validate_batch_id(batch_id)
    if not entries:
        raise TrashError("There are no files to move to quarantine.")
    for entry in entries:
        if entry.batch_id != batch_id:
            raise TrashError("Quarantine entries do not belong to this batch.")
    trash_root = trash_root_for(root)
    batch_dir = trash_root / batch_id
    if os.path.lexists(batch_dir):
        raise TrashError("The quarantine batch folder already exists.")
    seen_relative: set[str] = set()
    prepared: list[tuple[Path, Path, TrashEntry]] = []
    for entry in entries:
        try:
            relative_from_source = relative_path_for(root, entry.original_path)
            validate_relative_path(entry.relative_path)
            if relative_from_source != entry.relative_path:
                raise PathSafetyError(
                    f"Relative path does not match the original path: {entry.original_path}"
                )
            snapshot = inspect_file_under_root(root, entry.original_path)
        except PathSafetyError as exc:
            raise TrashError(f"Cannot move {entry.original_path}: {exc}") from exc
        if snapshot.size != entry.size or snapshot.mtime != entry.mtime:
            raise TrashError(f"Cannot move {entry.original_path}: the file changed after review.")
        if entry.relative_path in seen_relative:
            raise TrashError(f"Duplicate entry in removal batch: {entry.relative_path}")
        seen_relative.add(entry.relative_path)
        prepared.append((Path(snapshot.path), batch_dir / entry.relative_path, entry))

    moved: list[tuple[Path, Path]] = []
    created_dirs: list[Path] = []
    try:
        try:
            trash_root = _ensure_trash_root(root)
            batch_dir = trash_root / batch_id
            if os.path.lexists(batch_dir):
                raise TrashError("The quarantine batch folder already exists.")
            os.mkdir(batch_dir)
        except FileExistsError as exc:
            raise TrashError("The quarantine batch folder already exists.") from exc
        except OSError as exc:
            raise TrashError(f"Could not prepare quarantine folder: {exc.strerror or exc}") from exc
        for source, destination, _entry in prepared:
            parent = destination.parent
            missing: list[Path] = []
            cursor = parent
            while cursor != batch_dir and not os.path.lexists(cursor):
                missing.append(cursor)
                cursor = cursor.parent
            if cursor != batch_dir and os.path.islink(cursor):
                raise TrashError(f"Refusing symlink in quarantine path: {cursor}")
            for directory in reversed(missing):
                os.mkdir(directory)
                created_dirs.append(directory)
            if os.path.lexists(destination):
                raise TrashError(f"Quarantine target already exists: {destination}")
            move_path(source, destination)
            moved.append((source, destination))
        _write_manifest(batch_dir, manifest)
        try:
            commit()
        except Exception as exc:
            raise TrashError(
                "Could not record the removal in the library database; all files were moved back."
            ) from exc
    except Exception as exc:
        errors = _rollback_moves(moved, created_dirs)
        manifest_file = batch_dir / "manifest.json"
        if not errors:
            with contextlib.suppress(OSError):
                manifest_file.unlink(missing_ok=True)
            _cleanup_empty_tree(batch_dir)
            # Remove the shared quarantine folders only when they are empty.
            with contextlib.suppress(OSError):
                trash_root.rmdir()
            with contextlib.suppress(OSError):
                (root / ".wavetwin").rmdir()
        if isinstance(exc, TrashError):
            if errors:
                raise TrashError(
                    f"{exc} Some files could not be moved back: " + "; ".join(errors),
                    rollback_errors=errors,
                ) from exc
            raise
        if errors:
            raise TrashError(
                f"Quarantine failed: {exc}. Some files could not be moved back: "
                + "; ".join(errors),
                rollback_errors=errors,
            ) from exc
        raise TrashError(f"Quarantine failed: {exc}") from exc
    return batch_dir


def _is_real_directory(path: Path) -> bool:
    try:
        info = os.lstat(path)
    except OSError:
        return False
    return stat.S_ISDIR(info.st_mode) and not stat.S_ISLNK(info.st_mode)


def _validate_trash_file(
    batch_dir: Path, relative: str, expected_size: int, conflicts: list[str]
) -> Path | None:
    try:
        parts = validate_relative_path(relative)
    except PathSafetyError as exc:
        conflicts.append(str(exc))
        return None
    current = batch_dir
    if not _is_real_directory(current):
        conflicts.append(f"Quarantine batch folder is missing or unsafe: {current}")
        return None
    for part in parts[:-1]:
        current = current / part
        try:
            info = os.lstat(current)
        except OSError:
            conflicts.append(f"Quarantined file is missing: {current}")
            return None
        if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
            conflicts.append(f"Quarantine path is not a regular folder: {current}")
            return None
    leaf = current / parts[-1]
    try:
        info = os.lstat(leaf)
    except OSError:
        conflicts.append(f"Quarantined file is missing: {leaf}")
        return None
    if stat.S_ISLNK(info.st_mode):
        conflicts.append(f"Refusing symlink in quarantine: {leaf}")
        return None
    if not stat.S_ISREG(info.st_mode):
        conflicts.append(f"Quarantined file is not a regular file: {leaf}")
        return None
    if info.st_size != expected_size:
        conflicts.append(f"Quarantined file changed size: {leaf}")
        return None
    return leaf


def _target_conflicts(root: Path, relative: str, conflicts: list[str]) -> Path | None:
    try:
        target = safe_target_under(root, relative)
    except PathSafetyError as exc:
        conflicts.append(str(exc))
        return None
    parts = validate_relative_path(relative)
    current = Path(root)
    for part in parts[:-1]:
        current = current / part
        if not os.path.lexists(current):
            break
        try:
            info = os.lstat(current)
        except OSError as exc:
            conflicts.append(f"Cannot inspect {current}: {exc.strerror or exc}")
            return None
        if stat.S_ISLNK(info.st_mode):
            conflicts.append(f"Target folder is a symlink: {current}")
            return None
        if not stat.S_ISDIR(info.st_mode):
            conflicts.append(f"Target parent is not a folder: {current}")
            return None
    if os.path.lexists(target):
        conflicts.append(f"Destination already exists: {target}")
        return None
    return target


def _ensure_target_parents(target: Path, root: Path, created: list[Path]) -> None:
    relative_parts = target.relative_to(root).parts[:-1]
    current = Path(root)
    for part in relative_parts:
        current = current / part
        if os.path.lexists(current):
            info = os.lstat(current)
            if stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
                raise OSError(f"Target parent is not a regular folder: {current}")
            continue
        os.mkdir(current)
        created.append(current)


def restore_batch_files(
    root: Path,
    batch: TrashBatch,
    commit: Callable[[], None],
    extra_conflicts: Sequence[str] = (),
) -> None:
    """Restore every entry of a batch or none of them.

    Preflight checks every quarantined file and target path before moving
    anything. Restore never overwrites an existing path. On any failure all
    already-restored files are moved back to quarantine and new empty folders
    are removed.
    """
    root = Path(root)
    _validate_batch_id(batch.batch_id)
    if batch.library_root != str(root):
        raise RestoreConflictError(
            "This quarantine batch belongs to a different library location.",
            [f"Batch root: {batch.library_root}; current root: {root}"],
        )
    if batch.state != "quarantined":
        raise RestoreConflictError("This quarantine batch has already been restored.", [])
    if not batch.entries:
        raise RestoreError("This quarantine batch has no recorded entries.")
    conflicts: list[str] = list(extra_conflicts)
    trash_root = trash_root_for(root)
    if not _is_real_directory(root / ".wavetwin") or not _is_real_directory(trash_root):
        conflicts.append(f"Quarantine folder is missing or unsafe: {trash_root}")
    batch_dir = trash_root / batch.batch_id
    if not _is_real_directory(batch_dir):
        conflicts.append(f"Quarantine batch folder is missing or unsafe: {batch_dir}")

    planned: list[tuple[Path, Path]] = []
    for entry in batch.entries:
        trash_file: Path | None = None
        if _is_real_directory(trash_root):
            trash_file = _validate_trash_file(batch_dir, entry.relative_path, entry.size, conflicts)
        target = _target_conflicts(root, entry.relative_path, conflicts)
        if target is not None and target != Path(entry.original_path):
            conflicts.append(
                f"Recorded path does not match the library root: {entry.original_path}"
            )
            target = None
        if trash_file is not None and target is not None:
            planned.append((trash_file, target))
    if conflicts:
        raise RestoreConflictError("Cannot restore this batch. Nothing was moved.", conflicts)

    moved: list[tuple[Path, Path]] = []
    created_dirs: list[Path] = []
    try:
        for trash_file, target in planned:
            _ensure_target_parents(target, root, created_dirs)
            if os.path.lexists(target):
                raise RestoreConflictError(
                    "Cannot restore this batch. Nothing was moved.",
                    [f"Destination already exists: {target}"],
                )
            move_path(trash_file, target)
            moved.append((trash_file, target))
        try:
            commit()
        except Exception as exc:
            raise RestoreError(
                "Could not record the restore in the library database; "
                "all files were returned to quarantine."
            ) from exc
    except Exception as exc:
        errors: list[str] = []
        for trash_file, target in reversed(moved):
            try:
                move_path(target, trash_file)
            except OSError as rollback_exc:
                errors.append(
                    f"Could not move {target} back to quarantine: "
                    f"{rollback_exc.strerror or rollback_exc}"
                )
        for directory in reversed(created_dirs):
            with contextlib.suppress(OSError):
                os.rmdir(directory)
        if isinstance(exc, RestoreError):
            if errors:
                raise RestoreError(
                    f"{exc} Some files could not be returned to quarantine: " + "; ".join(errors),
                    rollback_errors=errors,
                ) from exc
            raise
        message = str(exc)
        if errors:
            raise RestoreError(
                f"Restore failed: {message}. Some files could not be returned to quarantine: "
                + "; ".join(errors),
                rollback_errors=errors,
            ) from exc
        raise RestoreError(f"Restore failed: {message}") from exc
