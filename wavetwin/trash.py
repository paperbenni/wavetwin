"""Atomic quarantine moves, restores and crash reconciliation.

Moves happen on the same filesystem so each rename is atomic. Every directory
operation is relative to an opened, verified library root descriptor without
following symlinks. Restores use an atomic no-replace rename so an existing
target is never overwritten. A durable pending manifest is written before any
move, finalized after the database commit, and pending or orphaned batches are
reconciled safely on service startup.
"""

from __future__ import annotations

import contextlib
import contextvars
import ctypes
import errno
import json
import logging
import os
import re
import secrets
import sqlite3
import stat
from collections.abc import Callable, Generator, Mapping, Sequence
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

from wavetwin.audio import fingerprint_file, tool_input_path
from wavetwin.domain import (
    DatabaseError,
    FileChangedError,
    FileMissingError,
    PathSafetyError,
    RestoreConflictError,
    RestoreError,
    TrashBatch,
    TrashEntry,
    TrashError,
)
from wavetwin.paths import (
    TRASH_DIR_PARTS,
    FileIdentity,
    RootIdentity,
    create_child_dir_fd,
    inspect_beneath_root_fd,
    open_child_dir_fd,
    open_parent_and_name_fd,
    open_regular_file_fd,
    open_subdir_fd,
    open_verified_root,
    relative_path_for,
    snapshot_from_fd,
    snapshot_from_stat,
    snapshot_identity,
    stat_child,
    validate_relative_path,
    verify_library_root,
    verify_open_file_unchanged,
)

log = logging.getLogger(__name__)

_BATCH_ID_PATTERN = re.compile(r"[0-9A-Za-z][0-9A-Za-z._-]*")
_MANIFEST_NAME = "manifest.json"
_RENAME_NOREPLACE = 1
_O_CLOEXEC = getattr(os, "O_CLOEXEC", 0)
_O_NOFOLLOW = getattr(os, "O_NOFOLLOW", 0)
_DIR_OPEN_FLAGS = os.O_RDONLY | getattr(os, "O_DIRECTORY", 0) | _O_CLOEXEC

_RENAMEAT2_FN: Any = None
_RENAMEAT2_LOADED = False


@dataclass(frozen=True, slots=True)
class _MoveContext:
    source_dir_fd: int
    source_name: str
    dest_dir_fd: int
    dest_name: str
    expected_source: FileIdentity | None = None


_MOVE_CONTEXT: contextvars.ContextVar[_MoveContext | None] = contextvars.ContextVar(
    "wavetwin_move_context", default=None
)


def _get_renameat2() -> Any:
    global _RENAMEAT2_FN, _RENAMEAT2_LOADED
    if _RENAMEAT2_LOADED:
        return _RENAMEAT2_FN
    _RENAMEAT2_LOADED = True
    try:
        library = ctypes.CDLL(None, use_errno=True)
        function = getattr(library, "renameat2", None)
        if function is None:
            return None
        function.argtypes = [
            ctypes.c_int,
            ctypes.c_char_p,
            ctypes.c_int,
            ctypes.c_char_p,
            ctypes.c_uint,
        ]
        function.restype = ctypes.c_int
        _RENAMEAT2_FN = function
    except (OSError, AttributeError):
        _RENAMEAT2_FN = None
    return _RENAMEAT2_FN


def _rename_noreplace_at(
    source_dir_fd: int, source_name: str, dest_dir_fd: int, dest_name: str
) -> None:
    """Atomically rename without replacing an existing destination."""
    function = _get_renameat2()
    if function is not None:
        result = function(
            source_dir_fd,
            os.fsencode(source_name),
            dest_dir_fd,
            os.fsencode(dest_name),
            _RENAME_NOREPLACE,
        )
        if result == 0:
            return
        error = ctypes.get_errno()
        unsupported = {errno.EINVAL, errno.ENOSYS}
        if hasattr(errno, "ENOTSUP"):
            unsupported.add(errno.ENOTSUP)
        if error not in unsupported:
            raise OSError(error, os.strerror(error), dest_name)
    # Portable fallback: hardlink fails if the destination exists, then unlink
    # the source. Parent directory descriptors and no-follow are preserved.
    try:
        os.link(
            source_name,
            dest_name,
            src_dir_fd=source_dir_fd,
            dst_dir_fd=dest_dir_fd,
            follow_symlinks=False,
        )
    except OSError as exc:
        raise OSError(exc.errno, exc.strerror or str(exc), dest_name) from exc
    try:
        os.unlink(source_name, dir_fd=source_dir_fd)
    except BaseException:
        with contextlib.suppress(OSError):
            os.unlink(dest_name, dir_fd=dest_dir_fd)
        raise


def _rename_noreplace_paths(source: Path, destination: Path) -> None:
    source_path = Path(source)
    destination_path = Path(destination)
    try:
        source_parent = os.open(source_path.parent, _DIR_OPEN_FLAGS)
    except OSError as exc:
        raise OSError(exc.errno, exc.strerror or str(exc), str(source_path)) from exc
    try:
        try:
            destination_parent = os.open(destination_path.parent, _DIR_OPEN_FLAGS)
        except OSError as exc:
            raise OSError(exc.errno, exc.strerror or str(exc), str(destination_path)) from exc
        try:
            _rename_noreplace_at(
                source_parent,
                source_path.name,
                destination_parent,
                destination_path.name,
            )
        finally:
            os.close(destination_parent)
    finally:
        os.close(source_parent)


@contextmanager
def _move_context_at(
    source_dir_fd: int,
    source_name: str,
    dest_dir_fd: int,
    dest_name: str,
    *,
    expected_source: FileIdentity | None = None,
) -> Generator[None]:
    token = _MOVE_CONTEXT.set(
        _MoveContext(
            source_dir_fd=source_dir_fd,
            source_name=source_name,
            dest_dir_fd=dest_dir_fd,
            dest_name=dest_name,
            expected_source=expected_source,
        )
    )
    try:
        yield
    finally:
        _MOVE_CONTEXT.reset(token)


def move_path(source: Path, destination: Path) -> None:
    """Move one path with an atomic same-filesystem no-replace rename.

    Kept as a module-level function so tests can simulate move failures. When
    called inside quarantine or restore, the actual rename is relative to
    already opened directory descriptors and never overwrites a target.
    """
    context = _MOVE_CONTEXT.get()
    if context is not None:
        for path_arg, dir_fd, label in (
            (Path(source), context.source_dir_fd, "source"),
            (Path(destination), context.dest_dir_fd, "destination"),
        ):
            try:
                parent_info = os.lstat(path_arg.parent)
                opened_info = os.fstat(dir_fd)
            except OSError as exc:
                raise FileChangedError(
                    f"Could not re-verify the {label} folder for {path_arg}: {exc.strerror or exc}"
                ) from exc
            if (
                stat.S_ISLNK(parent_info.st_mode)
                or not stat.S_ISDIR(parent_info.st_mode)
                or (parent_info.st_dev, parent_info.st_ino)
                != (opened_info.st_dev, opened_info.st_ino)
            ):
                raise FileChangedError(f"The {label} folder changed before moving {path_arg}")
        if context.expected_source is not None:
            try:
                info = os.stat(
                    context.source_name,
                    dir_fd=context.source_dir_fd,
                    follow_symlinks=False,
                )
            except OSError as exc:
                raise FileChangedError(
                    f"Source file disappeared before moving: {source}: {exc.strerror or exc}"
                ) from exc
            if stat.S_ISLNK(info.st_mode) or not stat.S_ISREG(info.st_mode):
                raise FileChangedError(f"Source file is no longer a regular file: {source}")
            actual = (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns)
            if actual != context.expected_source:
                raise FileChangedError(f"Source file changed before moving: {source}")
        _rename_noreplace_at(
            context.source_dir_fd,
            context.source_name,
            context.dest_dir_fd,
            context.dest_name,
        )
        return
    _rename_noreplace_paths(source, destination)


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


def trash_root_for(root: Path) -> Path:
    """Return the quarantine root under the resolved library root."""
    return Path(root) / ".wavetwin" / "trash"


def _fsync_fd(fd: int) -> None:
    with contextlib.suppress(OSError):
        os.fsync(fd)


def _close(fd: int | None) -> None:
    if fd is not None:
        with contextlib.suppress(OSError):
            os.close(fd)


def _write_manifest_at(batch_fd: int, manifest: dict[str, Any]) -> None:
    payload = (json.dumps(manifest, indent=2, sort_keys=False) + "\n").encode("utf-8")
    temp_name = f".manifest.{secrets.token_hex(6)}.tmp"
    descriptor = os.open(
        temp_name,
        os.O_WRONLY | os.O_CREAT | os.O_EXCL | _O_NOFOLLOW | _O_CLOEXEC,
        0o600,
        dir_fd=batch_fd,
    )
    try:
        with os.fdopen(descriptor, "wb") as handle:
            handle.write(payload)
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temp_name, _MANIFEST_NAME, src_dir_fd=batch_fd, dst_dir_fd=batch_fd)
        _fsync_fd(batch_fd)
    except BaseException:
        with contextlib.suppress(OSError):
            os.unlink(temp_name, dir_fd=batch_fd)
        raise


def _read_manifest_at(batch_fd: int) -> dict[str, Any] | None:
    try:
        descriptor = os.open(
            _MANIFEST_NAME, os.O_RDONLY | _O_NOFOLLOW | _O_CLOEXEC, dir_fd=batch_fd
        )
    except OSError:
        return None
    try:
        with os.fdopen(descriptor, "rb") as handle:
            raw = handle.read()
        payload = json.loads(raw.decode("utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError):
        return None
    return payload if isinstance(payload, dict) else None


def _entry_manifest_dict(entry: TrashEntry) -> dict[str, Any]:
    return {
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
        "metadata_fresh": entry.metadata_fresh,
    }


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
        "version": 2,
        "state": "pending_quarantine",
        "batch_id": batch_id,
        "created_at": created_at,
        "library_root": library_root,
        "keepers": list(keepers),
        "entries": [_entry_manifest_dict(entry) for entry in entries],
    }


def _remove_created_dirs(base_fd: int, created: Sequence[tuple[str, ...]]) -> None:
    for relative in reversed(list(created)):
        if not relative:
            continue
        parent_fd: int | None = None
        try:
            parent_fd = open_subdir_fd(base_fd, relative[:-1])
            os.rmdir(relative[-1], dir_fd=parent_fd)
        except (OSError, PathSafetyError):
            pass
        finally:
            _close(parent_fd)


def _remove_empty_subdirs_fd(dir_fd: int) -> None:
    try:
        names = sorted(os.listdir(dir_fd))
    except OSError:
        return
    for name in names:
        try:
            info = stat_child(dir_fd, name)
        except PathSafetyError:
            continue
        if info is None or stat.S_ISLNK(info.st_mode) or not stat.S_ISDIR(info.st_mode):
            continue
        try:
            child_fd = open_child_dir_fd(dir_fd, name)
        except (OSError, PathSafetyError):
            continue
        try:
            _remove_empty_subdirs_fd(child_fd)
        finally:
            _close(child_fd)
        with contextlib.suppress(OSError):
            os.rmdir(name, dir_fd=dir_fd)


def _open_or_create_trash_dirs(root_fd: int) -> int:
    dot_fd = open_subdir_fd(root_fd, (".wavetwin",), create=True)
    try:
        return open_subdir_fd(dot_fd, ("trash",), create=True)
    finally:
        _close(dot_fd)


def _cleanup_empty_trash_parents(root_fd: int) -> None:
    dot_fd: int | None = None
    try:
        dot_fd = open_subdir_fd(root_fd, (".wavetwin",))
        with contextlib.suppress(OSError):
            os.rmdir("trash", dir_fd=dot_fd)
    except (OSError, PathSafetyError):
        pass
    finally:
        _close(dot_fd)
    with contextlib.suppress(OSError):
        os.rmdir(".wavetwin", dir_fd=root_fd)


def _rollback_quarantine_moves(
    root: Path,
    root_fd: int,
    batch_fd: int,
    batch_id: str,
    moved: Sequence[tuple[TrashEntry, tuple[str, ...], FileIdentity]],
) -> list[str]:
    errors: list[str] = []
    batch_dir = trash_root_for(root) / batch_id
    for entry, parts, expected_identity in reversed(list(moved)):
        source_parent_fd: int | None = None
        dest_parent_fd: int | None = None
        try:
            try:
                dest_parent_fd, dest_name = open_parent_and_name_fd(batch_fd, parts)
                dest_info = stat_child(dest_parent_fd, dest_name)
            except (OSError, PathSafetyError):
                continue
            if dest_info is None:
                continue
            if (
                stat.S_ISLNK(dest_info.st_mode)
                or not stat.S_ISREG(dest_info.st_mode)
                or (dest_info.st_dev, dest_info.st_ino, dest_info.st_size, dest_info.st_mtime_ns)
                != expected_identity
            ):
                errors.append(
                    f"Unexpected file in quarantine path: {batch_dir / entry.relative_path}"
                )
                continue
            try:
                source_parent_fd, source_name = open_parent_and_name_fd(root_fd, parts)
            except (OSError, PathSafetyError) as exc:
                errors.append(
                    f"Could not move {batch_dir / entry.relative_path} back to "
                    f"{entry.original_path}: {exc}"
                )
                continue
            if stat_child(source_parent_fd, source_name) is not None:
                errors.append(
                    f"Could not move {batch_dir / entry.relative_path} back to "
                    f"{entry.original_path}: destination exists"
                )
                continue
            try:
                with _move_context_at(
                    dest_parent_fd,
                    dest_name,
                    source_parent_fd,
                    source_name,
                    expected_source=expected_identity,
                ):
                    move_path(batch_dir / entry.relative_path, Path(entry.original_path))
            except Exception as exc:
                errors.append(
                    f"Could not move {batch_dir / entry.relative_path} back to "
                    f"{entry.original_path}: {exc}"
                )
        finally:
            _close(source_parent_fd)
            _close(dest_parent_fd)
    return errors


def _verify_commit_outcome(verify_commit: Callable[[], bool] | None) -> bool | None:
    """Return whether a commit persisted, or None when that cannot be checked."""
    if verify_commit is None:
        return False
    try:
        return bool(verify_commit())
    except BaseException:
        log.warning(
            "Could not verify whether a database commit persisted; leaving files in place "
            "for startup reconciliation",
            exc_info=True,
        )
        return None


def quarantine_batch(
    root: Path,
    batch_id: str,
    entries: Sequence[TrashEntry],
    manifest: dict[str, Any],
    commit: Callable[[], None],
    *,
    expected_root: RootIdentity | None = None,
    expected_files: Mapping[str, FileIdentity] | None = None,
    verify_commit: Callable[[], bool] | None = None,
) -> Path:
    """Move entries into a fresh quarantine batch and commit the database change.

    Preflight validates every source before any move. A durable pending
    manifest is written and fsynced before the first move. On any failure or
    BaseException before a persisted commit all moved files are put back without
    overwriting anything and the freshly created batch folder is cleaned up when
    possible. When verify_commit confirms the database commit persisted despite
    an exception, files stay in quarantine and the manifest is finalized.
    """
    root = Path(root)
    _validate_batch_id(batch_id)
    if not entries:
        raise TrashError("There are no files to move to quarantine.")
    for entry in entries:
        if entry.batch_id != batch_id:
            raise TrashError("Quarantine entries do not belong to this batch.")
    expected_map = dict(expected_files or {})
    batch_dir = trash_root_for(root) / batch_id

    with open_verified_root(root, expected_root) as (root_fd, identity):
        seen_relative: set[str] = set()
        prepared: list[tuple[TrashEntry, tuple[str, ...]]] = []
        for entry in entries:
            try:
                relative_from_source = relative_path_for(root, entry.original_path)
                validate_relative_path(entry.relative_path)
                if relative_from_source != entry.relative_path:
                    raise PathSafetyError(
                        f"Relative path does not match the original path: {entry.original_path}"
                    )
                if entry.relative_path in seen_relative:
                    raise TrashError(f"Duplicate entry in removal batch: {entry.relative_path}")
                seen_relative.add(entry.relative_path)
                parts = validate_relative_path(entry.relative_path)
                snapshot = inspect_beneath_root_fd(root_fd, parts, entry.original_path)
            except PathSafetyError as exc:
                raise TrashError(f"Cannot move {entry.original_path}: {exc}") from exc
            if snapshot.size != entry.size or snapshot.mtime != entry.mtime:
                raise TrashError(
                    f"Cannot move {entry.original_path}: the file changed after review."
                )
            expected_identity = expected_map.get(entry.relative_path)
            if expected_identity is not None and snapshot_identity(snapshot) != expected_identity:
                raise TrashError(
                    f"Cannot move {entry.original_path}: the file changed after review."
                )
            prepared.append((entry, parts))

        trash_fd: int | None = None
        batch_fd: int | None = None
        moved: list[tuple[TrashEntry, tuple[str, ...], FileIdentity]] = []
        created_batch_dirs: list[tuple[str, ...]] = []
        pending_manifest = dict(manifest)
        pending_manifest["version"] = 2
        pending_manifest["state"] = "pending_quarantine"
        pending_manifest["batch_id"] = batch_id
        pending_manifest["library_root"] = str(root)
        commit_succeeded = False

        try:
            try:
                trash_fd = _open_or_create_trash_dirs(root_fd)
                batch_fd = create_child_dir_fd(trash_fd, batch_id)
                _fsync_fd(trash_fd)
            except FileExistsError as exc:
                raise TrashError("The quarantine batch folder already exists.") from exc
            except (OSError, PathSafetyError) as exc:
                raise TrashError(f"Could not prepare quarantine folder: {exc}") from exc
            try:
                _write_manifest_at(batch_fd, pending_manifest)
            except OSError as exc:
                raise TrashError(
                    f"Could not write quarantine manifest: {exc.strerror or exc}"
                ) from exc

            for entry, parts in prepared:
                source_parent_fd: int | None = None
                dest_parent_fd: int | None = None
                try:
                    verify_library_root(root, identity)
                    try:
                        source_parent_fd, source_name = open_parent_and_name_fd(root_fd, parts)
                        source_info = stat_child(source_parent_fd, source_name)
                        if source_info is None:
                            raise TrashError(f"Cannot move {entry.original_path}: file is missing.")
                        snapshot = snapshot_from_stat(
                            entry.original_path,
                            source_info,
                            display_path=entry.original_path,
                        )
                    except PathSafetyError as exc:
                        raise TrashError(f"Cannot move {entry.original_path}: {exc}") from exc
                    if snapshot.size != entry.size or snapshot.mtime != entry.mtime:
                        raise TrashError(
                            f"Cannot move {entry.original_path}: the file changed after review."
                        )
                    expected_identity = expected_map.get(entry.relative_path)
                    if (
                        expected_identity is not None
                        and snapshot_identity(snapshot) != expected_identity
                    ):
                        raise TrashError(
                            f"Cannot move {entry.original_path}: the file changed after review."
                        )
                    try:
                        dest_parent_fd, dest_name = open_parent_and_name_fd(
                            batch_fd,
                            parts,
                            create=True,
                            created=created_batch_dirs,
                        )
                    except (OSError, PathSafetyError) as exc:
                        raise TrashError(
                            f"Could not prepare quarantine target for {entry.original_path}: {exc}"
                        ) from exc
                    if stat_child(dest_parent_fd, dest_name) is not None:
                        raise TrashError(
                            f"Quarantine target already exists: {batch_dir / entry.relative_path}"
                        )
                    moved.append((entry, parts, snapshot_identity(snapshot)))
                    with _move_context_at(
                        source_parent_fd,
                        source_name,
                        dest_parent_fd,
                        dest_name,
                        expected_source=snapshot_identity(snapshot),
                    ):
                        move_path(Path(entry.original_path), batch_dir / entry.relative_path)
                finally:
                    _close(source_parent_fd)
                    _close(dest_parent_fd)

            _fsync_fd(batch_fd)
            commit_error: BaseException | None = None
            try:
                commit()
            except BaseException as exc:
                commit_error = exc
            if commit_error is not None:
                persisted = _verify_commit_outcome(verify_commit)
                if persisted is None:
                    commit_succeeded = True
                    raise commit_error
                if not persisted:
                    if isinstance(commit_error, Exception):
                        raise TrashError(
                            "Could not record the removal in the library database; "
                            "all files were moved back."
                        ) from commit_error
                    raise commit_error
                commit_succeeded = True
                repaired_manifest = dict(pending_manifest)
                repaired_manifest["state"] = "quarantined"
                try:
                    _write_manifest_at(batch_fd, repaired_manifest)
                except BaseException:
                    log.warning(
                        "Could not finalize committed quarantine manifest for %s; "
                        "startup reconciliation will finalize it.",
                        batch_id,
                        exc_info=True,
                    )
                raise commit_error
            commit_succeeded = True
            final_manifest = dict(pending_manifest)
            final_manifest["state"] = "quarantined"
            try:
                _write_manifest_at(batch_fd, final_manifest)
            except Exception:
                log.warning(
                    "Could not finalize quarantine manifest for %s; startup reconciliation "
                    "will finalize it.",
                    batch_id,
                    exc_info=True,
                )
            return batch_dir
        except BaseException as exc:
            if commit_succeeded:
                raise
            errors: list[str] = []
            if batch_fd is not None:
                errors = _rollback_quarantine_moves(root, root_fd, batch_fd, batch_id, moved)
                if not errors:
                    with contextlib.suppress(OSError):
                        os.unlink(_MANIFEST_NAME, dir_fd=batch_fd)
                    _remove_created_dirs(batch_fd, created_batch_dirs)
                    _remove_empty_subdirs_fd(batch_fd)
            if not errors:
                _close(batch_fd)
                batch_fd = None
                if trash_fd is not None:
                    with contextlib.suppress(OSError):
                        os.rmdir(batch_id, dir_fd=trash_fd)
                    _close(trash_fd)
                    trash_fd = None
                    _cleanup_empty_trash_parents(root_fd)
            if isinstance(exc, Exception):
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
            if errors:
                log.error(
                    "Quarantine interrupted for %s with rollback errors: %s",
                    batch_id,
                    "; ".join(errors),
                )
            raise
        finally:
            _close(batch_fd)
            _close(trash_fd)


def _preflight_quarantine_file(
    batch_fd: int | None,
    batch_dir: Path,
    parts: Sequence[str],
    entry: TrashEntry,
    conflicts: list[str],
) -> FileIdentity | None:
    if batch_fd is None:
        return None
    display = str(batch_dir / entry.relative_path)
    parent_fd: int | None = None
    try:
        try:
            parent_fd = open_subdir_fd(batch_fd, parts[:-1])
        except FileMissingError:
            conflicts.append(f"Quarantined file is missing: {display}")
            return None
        except PathSafetyError as exc:
            conflicts.append(f"Quarantine path is not a regular folder: {display} ({exc})")
            return None
        info = stat_child(parent_fd, parts[-1])
        if info is None:
            conflicts.append(f"Quarantined file is missing: {display}")
            return None
        if stat.S_ISLNK(info.st_mode):
            conflicts.append(f"Refusing symlink in quarantine: {display}")
            return None
        if not stat.S_ISREG(info.st_mode):
            conflicts.append(f"Quarantined file is not a regular file: {display}")
            return None
        if info.st_size != entry.size:
            conflicts.append(f"Quarantined file changed size: {display}")
            return None
        return (info.st_dev, info.st_ino, info.st_size, info.st_mtime_ns)
    except PathSafetyError as exc:
        conflicts.append(f"Cannot inspect quarantined file {display}: {exc}")
        return None
    finally:
        _close(parent_fd)


def _preflight_restore_target(
    root_fd: int, root: Path, parts: Sequence[str], conflicts: list[str]
) -> None:
    target = str(root.joinpath(*parts))
    parent_fd: int | None = None
    try:
        parent_fd = open_subdir_fd(root_fd, parts[:-1])
    except FileMissingError:
        return
    except PathSafetyError as exc:
        conflicts.append(f"Target folder is not safe for {target}: {exc}")
        return
    try:
        if stat_child(parent_fd, parts[-1]) is not None:
            conflicts.append(f"Destination already exists: {target}")
    finally:
        _close(parent_fd)


def _rollback_restore_moves(
    root: Path,
    root_fd: int,
    batch_fd: int,
    batch_id: str,
    moved: Sequence[tuple[TrashEntry, tuple[str, ...], FileIdentity]],
) -> list[str]:
    errors: list[str] = []
    batch_dir = trash_root_for(root) / batch_id
    for entry, parts, expected_identity in reversed(list(moved)):
        source_parent_fd: int | None = None
        dest_parent_fd: int | None = None
        try:
            try:
                source_parent_fd, source_name = open_parent_and_name_fd(root_fd, parts)
                source_info = stat_child(source_parent_fd, source_name)
            except (OSError, PathSafetyError):
                continue
            if source_info is None:
                continue
            if (
                stat.S_ISLNK(source_info.st_mode)
                or not stat.S_ISREG(source_info.st_mode)
                or (
                    source_info.st_dev,
                    source_info.st_ino,
                    source_info.st_size,
                    source_info.st_mtime_ns,
                )
                != expected_identity
            ):
                continue
            try:
                dest_parent_fd, dest_name = open_parent_and_name_fd(batch_fd, parts, create=True)
            except (OSError, PathSafetyError) as exc:
                errors.append(f"Could not move {entry.original_path} back to quarantine: {exc}")
                continue
            if stat_child(dest_parent_fd, dest_name) is not None:
                errors.append(
                    f"Could not move {entry.original_path} back to quarantine: "
                    f"destination exists in {batch_dir}"
                )
                continue
            try:
                with _move_context_at(
                    source_parent_fd,
                    source_name,
                    dest_parent_fd,
                    dest_name,
                    expected_source=expected_identity,
                ):
                    move_path(
                        Path(entry.original_path),
                        batch_dir / entry.relative_path,
                    )
            except Exception as exc:
                errors.append(f"Could not move {entry.original_path} back to quarantine: {exc}")
        finally:
            _close(source_parent_fd)
            _close(dest_parent_fd)
    return errors


def restore_batch_files(
    root: Path,
    batch: TrashBatch,
    commit: Callable[[], None],
    extra_conflicts: Sequence[str] = (),
    *,
    expected_root: RootIdentity | None = None,
    verify_commit: Callable[[], bool] | None = None,
) -> None:
    """Restore every entry of a batch or none of them without overwriting.

    Preflight checks every quarantined file and target path before moving
    anything. A pending_restore journal is durable before the first move.
    Restore never overwrites an existing path. On any failure or BaseException
    before a persisted commit all already-restored files are returned to
    quarantine and new empty folders are removed. When verify_commit confirms
    the database commit persisted despite an exception, files stay restored and
    the manifest is finalized.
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
    batch_dir = trash_root_for(root) / batch.batch_id

    with open_verified_root(root, expected_root) as (root_fd, identity):
        conflicts: list[str] = list(extra_conflicts)
        trash_fd: int | None = None
        batch_fd: int | None = None
        try:
            try:
                trash_fd = open_subdir_fd(root_fd, TRASH_DIR_PARTS)
            except FileMissingError:
                conflicts.append(f"Quarantine folder is missing or unsafe: {trash_root_for(root)}")
            except PathSafetyError as exc:
                conflicts.append(f"Quarantine folder is missing or unsafe: {exc}")
            if trash_fd is not None:
                try:
                    batch_fd = open_child_dir_fd(trash_fd, batch.batch_id)
                except FileMissingError:
                    conflicts.append(f"Quarantine batch folder is missing or unsafe: {batch_dir}")
                except PathSafetyError as exc:
                    conflicts.append(f"Quarantine batch folder is missing or unsafe: {exc}")
            planned: list[tuple[TrashEntry, tuple[str, ...], FileIdentity]] = []
            for entry in batch.entries:
                target: Path | None = None
                try:
                    parts = validate_relative_path(entry.relative_path)
                    target = root.joinpath(*parts)
                    if str(target) != entry.original_path:
                        conflicts.append(
                            f"Recorded path does not match the library root: {entry.original_path}"
                        )
                        target = None
                except PathSafetyError as exc:
                    conflicts.append(str(exc))
                    parts = ()
                trash_identity = (
                    _preflight_quarantine_file(batch_fd, batch_dir, parts, entry, conflicts)
                    if parts
                    else None
                )
                if parts:
                    _preflight_restore_target(root_fd, root, parts, conflicts)
                if trash_identity is not None and target is not None:
                    planned.append((entry, parts, trash_identity))
            if conflicts:
                raise RestoreConflictError(
                    "Cannot restore this batch. Nothing was moved.", conflicts
                )
            if batch_fd is None:
                raise RestoreConflictError(
                    "Cannot restore this batch. Nothing was moved.",
                    [f"Quarantine batch folder is missing or unsafe: {batch_dir}"],
                )

            manifest = _read_manifest_at(batch_fd)
            if manifest is None:
                manifest = {
                    "version": 2,
                    "batch_id": batch.batch_id,
                    "created_at": batch.created_at,
                    "library_root": batch.library_root,
                    "keepers": [],
                    "entries": [_entry_manifest_dict(entry) for entry in batch.entries],
                }
            manifest["state"] = "pending_restore"
            try:
                _write_manifest_at(batch_fd, manifest)
            except OSError as exc:
                raise RestoreError(
                    f"Could not write restore journal: {exc.strerror or exc}. Nothing was moved."
                ) from exc

            moved: list[tuple[TrashEntry, tuple[str, ...], FileIdentity]] = []
            created_dirs: list[tuple[str, ...]] = []
            commit_succeeded = False
            try:
                for entry, parts, expected_identity in planned:
                    verify_library_root(root, identity)
                    source_parent_fd: int | None = None
                    dest_parent_fd: int | None = None
                    try:
                        try:
                            source_parent_fd, source_name = open_parent_and_name_fd(batch_fd, parts)
                            info = stat_child(source_parent_fd, source_name)
                            if info is None:
                                raise RestoreConflictError(
                                    "Cannot restore this batch. Nothing was moved.",
                                    [
                                        "Quarantined file is missing: "
                                        f"{batch_dir / entry.relative_path}"
                                    ],
                                )
                            identity_now = (
                                info.st_dev,
                                info.st_ino,
                                info.st_size,
                                info.st_mtime_ns,
                            )
                            if (
                                stat.S_ISLNK(info.st_mode)
                                or not stat.S_ISREG(info.st_mode)
                                or identity_now != expected_identity
                            ):
                                raise RestoreConflictError(
                                    "Cannot restore this batch. Nothing was moved.",
                                    [
                                        f"Quarantined file changed before restore: "
                                        f"{batch_dir / entry.relative_path}"
                                    ],
                                )
                            dest_parent_fd, dest_name = open_parent_and_name_fd(
                                root_fd,
                                parts,
                                create=True,
                                created=created_dirs,
                            )
                        except PathSafetyError as exc:
                            raise RestoreError(f"Restore failed: {exc}") from exc
                        if stat_child(dest_parent_fd, dest_name) is not None:
                            raise RestoreConflictError(
                                "Cannot restore this batch. Nothing was moved.",
                                [f"Destination already exists: {entry.original_path}"],
                            )
                        moved.append((entry, parts, expected_identity))
                        try:
                            with _move_context_at(
                                source_parent_fd,
                                source_name,
                                dest_parent_fd,
                                dest_name,
                                expected_source=expected_identity,
                            ):
                                move_path(
                                    batch_dir / entry.relative_path,
                                    Path(entry.original_path),
                                )
                        except FileExistsError as exc:
                            raise RestoreConflictError(
                                "Cannot restore this batch. Nothing was moved.",
                                [f"Destination already exists: {entry.original_path}"],
                            ) from exc
                    finally:
                        _close(source_parent_fd)
                        _close(dest_parent_fd)

                commit_error: BaseException | None = None
                try:
                    commit()
                except BaseException as exc:
                    commit_error = exc
                if commit_error is not None:
                    persisted = _verify_commit_outcome(verify_commit)
                    if persisted is None:
                        commit_succeeded = True
                        raise commit_error
                    if not persisted:
                        if isinstance(commit_error, Exception):
                            raise RestoreError(
                                "Could not record the restore in the library database; "
                                "all files were returned to quarantine."
                            ) from commit_error
                        raise commit_error
                    commit_succeeded = True
                    repaired_manifest = dict(manifest)
                    repaired_manifest["state"] = "restored"
                    try:
                        _write_manifest_at(batch_fd, repaired_manifest)
                    except BaseException:
                        log.warning(
                            "Could not finalize committed restore manifest for %s; "
                            "startup reconciliation will finalize it.",
                            batch.batch_id,
                            exc_info=True,
                        )
                    raise commit_error
                commit_succeeded = True
                final_manifest = dict(manifest)
                final_manifest["state"] = "restored"
                try:
                    _write_manifest_at(batch_fd, final_manifest)
                except Exception:
                    log.warning(
                        "Could not finalize restore manifest for %s; startup reconciliation "
                        "will finalize it.",
                        batch.batch_id,
                        exc_info=True,
                    )
                return
            except BaseException as exc:
                if commit_succeeded:
                    raise
                errors = _rollback_restore_moves(root, root_fd, batch_fd, batch.batch_id, moved)
                if not errors:
                    _remove_created_dirs(root_fd, created_dirs)
                    with contextlib.suppress(OSError):
                        os.unlink(_MANIFEST_NAME, dir_fd=batch_fd)
                    quarantined_manifest = dict(manifest)
                    quarantined_manifest["state"] = "quarantined"
                    try:
                        _write_manifest_at(batch_fd, quarantined_manifest)
                    except Exception:
                        log.warning(
                            "Could not restore quarantined manifest state for %s",
                            batch.batch_id,
                            exc_info=True,
                        )
                if isinstance(exc, RestoreConflictError):
                    if errors:
                        raise RestoreError(
                            f"{exc} Some files could not be returned to quarantine: "
                            + "; ".join(errors),
                            rollback_errors=errors,
                        ) from exc
                    raise
                if isinstance(exc, RestoreError):
                    if errors:
                        raise RestoreError(
                            f"{exc} Some files could not be returned to quarantine: "
                            + "; ".join(errors),
                            rollback_errors=errors,
                        ) from exc
                    raise
                if isinstance(exc, Exception):
                    message = str(exc)
                    if errors:
                        raise RestoreError(
                            f"Restore failed: {message}. Some files could not be returned to "
                            "quarantine: " + "; ".join(errors),
                            rollback_errors=errors,
                        ) from exc
                    raise RestoreError(f"Restore failed: {message}") from exc
                if errors:
                    log.error(
                        "Restore interrupted for %s with rollback errors: %s",
                        batch.batch_id,
                        "; ".join(errors),
                    )
                raise
        finally:
            _close(batch_fd)
            _close(trash_fd)


def _dir_is_empty_fd(dir_fd: int) -> bool:
    try:
        return not os.listdir(dir_fd)
    except OSError:
        return False


def _compare_manifest_entries(
    manifest: Mapping[str, Any], batch: TrashBatch, root: Path
) -> tuple[list[str], bool]:
    """Compare manifest entries with authoritative database batch entries."""
    warnings: list[str] = []
    mismatch = False
    batch_name = batch.batch_id
    if manifest.get("batch_id") not in (None, batch_name):
        warnings.append(f"Manifest for batch {batch_name} has a different batch id; repaired.")
        mismatch = True
    if manifest.get("library_root") not in (None, batch.library_root, str(root)):
        warnings.append(f"Manifest for batch {batch_name} has a different library root; repaired.")
        mismatch = True
    raw_entries = manifest.get("entries")
    db_entries = {entry.relative_path: entry for entry in batch.entries}
    if not isinstance(raw_entries, list):
        warnings.append(
            f"Manifest for batch {batch_name} has no valid entries; "
            "the database entries are authoritative."
        )
        return warnings, True
    seen: set[str] = set()
    for raw in raw_entries:
        if not isinstance(raw, dict):
            warnings.append(f"Manifest for batch {batch_name} contains an invalid entry; ignored.")
            mismatch = True
            continue
        relative = raw.get("relative_path")
        original_path = raw.get("original_path")
        if not isinstance(relative, str) or not isinstance(original_path, str):
            warnings.append(f"Manifest for batch {batch_name} contains an invalid entry; ignored.")
            mismatch = True
            continue
        try:
            parts = validate_relative_path(relative)
            target = root.joinpath(*parts)
            if str(target) != original_path:
                raise PathSafetyError(f"entry path does not match root: {original_path}")
        except PathSafetyError as exc:
            warnings.append(f"Manifest for batch {batch_name} has an unsafe entry: {exc}")
            mismatch = True
            continue
        entry = db_entries.get(relative)
        if entry is None:
            warnings.append(
                f"Manifest for batch {batch_name} lists unexpected entry {original_path}; ignored."
            )
            mismatch = True
            continue
        if original_path != entry.original_path:
            warnings.append(
                f"Manifest for batch {batch_name} entry {relative} has a different path "
                "than the database; ignored."
            )
            mismatch = True
            continue
        raw_track_id = raw.get("track_id")
        if raw_track_id is not None and raw_track_id != entry.original_track_id:
            warnings.append(
                f"Manifest for batch {batch_name} entry {relative} has a different track id "
                "than the database; ignored."
            )
            mismatch = True
            continue
        if relative in seen:
            warnings.append(
                f"Manifest for batch {batch_name} lists {relative} more than once; ignored."
            )
            mismatch = True
            continue
        seen.add(relative)
    missing = sorted(set(db_entries) - seen)
    if missing:
        warnings.append(
            f"Manifest for batch {batch_name} is missing database entries: "
            f"{', '.join(missing)}; database entries are authoritative."
        )
        mismatch = True
    return warnings, mismatch


def _collect_batch_extra_paths(batch_fd: int, expected: set[str]) -> list[str]:
    """Return unexpected non-manifest file paths inside a batch folder."""
    extras: list[str] = []

    def visit(dir_fd: int, prefix: tuple[str, ...]) -> None:
        try:
            names = sorted(os.listdir(dir_fd))
        except OSError:
            return
        for name in names:
            if not prefix and name == _MANIFEST_NAME:
                continue
            relative = "/".join((*prefix, name))
            try:
                info = stat_child(dir_fd, name)
            except PathSafetyError:
                extras.append(relative + " (unsafe)")
                continue
            if info is None:
                continue
            if stat.S_ISDIR(info.st_mode) and not stat.S_ISLNK(info.st_mode):
                child_fd: int | None = None
                try:
                    child_fd = open_child_dir_fd(dir_fd, name)
                except (OSError, PathSafetyError):
                    extras.append(relative + "/ (unsafe folder)")
                    continue
                try:
                    visit(child_fd, (*prefix, name))
                finally:
                    _close(child_fd)
            elif relative not in expected:
                extras.append(relative)

    visit(batch_fd, ())
    return extras


def _canonical_manifest(
    manifest: Mapping[str, Any], batch: TrashBatch, state: str
) -> dict[str, Any]:
    keepers = manifest.get("keepers")
    created_at = manifest.get("created_at")
    return {
        "version": 2,
        "state": state,
        "batch_id": batch.batch_id,
        "created_at": created_at if isinstance(created_at, str) else batch.created_at,
        "library_root": batch.library_root,
        "keepers": keepers if isinstance(keepers, list) else [],
        "entries": [_entry_manifest_dict(entry) for entry in batch.entries],
    }


def _write_reconciled_manifest(
    batch_fd: int, manifest: Mapping[str, Any], batch_name: str
) -> list[str]:
    try:
        _write_manifest_at(batch_fd, dict(manifest))
    except Exception as exc:
        return [f"Could not finalize manifest for {batch_name}: {exc}"]
    return []


_KnownTrack = tuple[int, int, float, tuple[int, ...]]


def _fingerprint_regular_file_at(
    dir_fd: int,
    parts: Sequence[str],
    display_path: str,
    *,
    expected_identity: FileIdentity | None = None,
) -> tuple[tuple[int, ...] | None, str | None]:
    """Fingerprint a regular file through a validated no-follow descriptor.

    Returns the full-length fingerprint and None on success, or None and an
    error description when the file cannot be opened safely, changed during
    verification, or could not be fingerprinted.
    """
    fd: int | None = None
    try:
        fd = open_regular_file_fd(dir_fd, parts, display_path)
        snapshot = snapshot_from_fd(fd, display_path)
        if expected_identity is not None and snapshot_identity(snapshot) != expected_identity:
            return None, "the file changed before fingerprinting"
        tool_path = tool_input_path(fd, display_path)
        fingerprint, _duration = fingerprint_file(tool_path)
        if not fingerprint:
            return None, "fingerprinting returned an empty result"
        verify_open_file_unchanged(fd, snapshot, display_path)
        current = inspect_beneath_root_fd(dir_fd, parts, display_path)
        if snapshot_identity(current) != snapshot_identity(snapshot):
            return None, "the file changed during fingerprinting"
        return fingerprint, None
    except Exception as exc:
        return None, str(exc) or type(exc).__name__
    finally:
        _close(fd)


def _reconcile_pending_restore_db(
    root_fd: int, batch_fd: int, batch: TrashBatch, root: Path
) -> tuple[list[str], bool]:
    """Roll back an interrupted restore using only authoritative database entries."""
    warnings: list[str] = []
    batch_dir = trash_root_for(root) / batch.batch_id
    conflicts = False
    for entry in batch.entries:
        relative = entry.relative_path
        original_path = entry.original_path
        try:
            parts = validate_relative_path(relative)
            target = root.joinpath(*parts)
            if str(target) != original_path:
                raise PathSafetyError(f"entry path does not match root: {original_path}")
        except PathSafetyError as exc:
            warnings.append(
                f"Cannot roll back pending restore {batch.batch_id} entry {original_path}: {exc}"
            )
            conflicts = True
            continue
        source_parent_fd: int | None = None
        dest_parent_fd: int | None = None
        try:
            try:
                root_snapshot = inspect_beneath_root_fd(root_fd, parts, original_path)
            except FileMissingError:
                root_snapshot = None
            except PathSafetyError as exc:
                warnings.append(f"Pending restore {batch.batch_id}: {exc}")
                conflicts = True
                continue
            try:
                batch_snapshot = inspect_beneath_root_fd(batch_fd, parts, str(batch_dir / relative))
            except FileMissingError:
                batch_snapshot = None
            except PathSafetyError as exc:
                warnings.append(f"Pending restore {batch.batch_id}: {exc}")
                conflicts = True
                continue
            if root_snapshot is None:
                continue
            if batch_snapshot is not None:
                warnings.append(
                    f"Cannot roll back pending restore {batch.batch_id}: "
                    f"both target and quarantine file exist for {original_path}"
                )
                conflicts = True
                continue
            if root_snapshot.size != entry.size or root_snapshot.mtime != entry.mtime:
                warnings.append(
                    f"Pending restore {batch.batch_id} target does not match the recorded "
                    f"file; left untouched: {original_path}"
                )
                conflicts = True
                continue
            if not entry.fingerprint:
                warnings.append(
                    f"Pending restore {batch.batch_id} has no recorded fingerprint for "
                    f"{original_path}; left untouched"
                )
                conflicts = True
                continue
            fingerprint, fingerprint_error = _fingerprint_regular_file_at(
                root_fd,
                parts,
                original_path,
                expected_identity=snapshot_identity(root_snapshot),
            )
            if fingerprint_error is not None:
                warnings.append(
                    f"Could not verify pending restore {batch.batch_id} target "
                    f"{original_path}: {fingerprint_error}; left untouched"
                )
                conflicts = True
                continue
            if fingerprint != entry.fingerprint:
                warnings.append(
                    f"Pending restore {batch.batch_id} target content does not match the "
                    f"recorded file; left untouched: {original_path}"
                )
                conflicts = True
                continue
            try:
                source_parent_fd, source_name = open_parent_and_name_fd(root_fd, parts)
                dest_parent_fd, dest_name = open_parent_and_name_fd(batch_fd, parts, create=True)
            except (OSError, PathSafetyError) as exc:
                warnings.append(
                    f"Could not roll back pending restore {batch.batch_id} file "
                    f"{original_path}: {exc}"
                )
                conflicts = True
                continue
            if stat_child(dest_parent_fd, dest_name) is not None:
                warnings.append(
                    f"Cannot roll back pending restore {batch.batch_id}: "
                    f"quarantine destination exists for {original_path}"
                )
                conflicts = True
                continue
            try:
                with _move_context_at(
                    source_parent_fd,
                    source_name,
                    dest_parent_fd,
                    dest_name,
                    expected_source=snapshot_identity(root_snapshot),
                ):
                    move_path(target, batch_dir / relative)
            except Exception as exc:
                warnings.append(
                    f"Could not roll back pending restore {batch.batch_id} file "
                    f"{original_path}: {exc}"
                )
                conflicts = True
        finally:
            _close(source_parent_fd)
            _close(dest_parent_fd)
    return warnings, conflicts


def _reconcile_pending_quarantine(
    root_fd: int,
    batch_fd: int,
    manifest: dict[str, Any],
    root: Path,
    batch_name: str,
    known_tracks: Mapping[str, _KnownTrack],
) -> tuple[list[str], bool]:
    warnings: list[str] = []
    clean = True
    if manifest.get("batch_id") not in (None, batch_name):
        return [
            f"Pending quarantine {batch_name} manifest batch id does not match; left untouched."
        ], False
    raw_entries = manifest.get("entries")
    if not isinstance(raw_entries, list):
        return [f"Pending quarantine {batch_name} has no valid entries; left untouched."], False
    batch_dir = trash_root_for(root) / batch_name
    expected_relative: set[str] = set()
    for raw in raw_entries:
        if not isinstance(raw, dict):
            warnings.append(f"Pending quarantine {batch_name} has an invalid entry.")
            clean = False
            continue
        relative = raw.get("relative_path")
        original_path = raw.get("original_path")
        if not isinstance(relative, str) or not isinstance(original_path, str):
            warnings.append(f"Pending quarantine {batch_name} has an invalid entry.")
            clean = False
            continue
        raw_size = raw.get("size")
        raw_mtime = raw.get("mtime")
        raw_track_id = raw.get("track_id")
        if (
            isinstance(raw_size, bool)
            or not isinstance(raw_size, (int, float))
            or isinstance(raw_mtime, bool)
            or not isinstance(raw_mtime, (int, float))
        ):
            warnings.append(f"Pending quarantine {batch_name} has an invalid entry.")
            clean = False
            continue
        try:
            parts = validate_relative_path(relative)
            target = root.joinpath(*parts)
            if str(target) != original_path:
                warnings.append(
                    f"Pending quarantine {batch_name} entry path does not match root: "
                    f"{original_path}"
                )
                clean = False
                continue
        except PathSafetyError as exc:
            warnings.append(f"Pending quarantine {batch_name}: {exc}")
            clean = False
            continue
        if isinstance(raw_track_id, bool) or not isinstance(raw_track_id, int):
            warnings.append(
                f"Pending quarantine {batch_name} entry track id does not match the library; "
                f"left untouched: {original_path}"
            )
            clean = False
            continue
        track = known_tracks.get(original_path)
        if track is None:
            warnings.append(
                f"Pending quarantine {batch_name} entry does not match a library track; "
                f"left untouched: {original_path}"
            )
            clean = False
            continue
        track_id, track_size, track_mtime, track_fingerprint = track
        if raw_track_id != track_id:
            warnings.append(
                f"Pending quarantine {batch_name} entry track id does not match the library; "
                f"left untouched: {original_path}"
            )
            clean = False
            continue
        if not track_fingerprint:
            warnings.append(
                f"Pending quarantine {batch_name} library track has no stored fingerprint; "
                f"left untouched: {original_path}"
            )
            clean = False
            continue
        expected_relative.add(relative)
        source_parent_fd: int | None = None
        dest_parent_fd: int | None = None
        try:
            try:
                batch_snapshot = inspect_beneath_root_fd(batch_fd, parts, str(batch_dir / relative))
            except FileMissingError:
                batch_snapshot = None
            except PathSafetyError as exc:
                warnings.append(f"Pending quarantine {batch_name}: {exc}")
                clean = False
                continue
            try:
                root_snapshot = inspect_beneath_root_fd(root_fd, parts, original_path)
            except FileMissingError:
                root_snapshot = None
            except PathSafetyError as exc:
                warnings.append(
                    f"Cannot roll back pending quarantine {batch_name} to {original_path}: {exc}"
                )
                clean = False
                continue
            if batch_snapshot is None:
                if root_snapshot is None:
                    warnings.append(f"Pending quarantine {batch_name} lost file: {original_path}")
                else:
                    warnings.append(
                        f"Pending quarantine {batch_name} file is missing from quarantine; "
                        f"left untouched: {original_path}"
                    )
                clean = False
                continue
            if batch_snapshot.size != float(raw_size) or batch_snapshot.mtime != float(raw_mtime):
                warnings.append(
                    f"Pending quarantine {batch_name} entry does not match the quarantined "
                    f"file; left untouched: {original_path}"
                )
                clean = False
                continue
            if root_snapshot is not None:
                warnings.append(
                    f"Cannot roll back pending quarantine {batch_name}: "
                    f"destination already exists: {original_path}"
                )
                clean = False
                continue
            if (
                float(raw_size) != float(track_size)
                or float(raw_mtime) != track_mtime
                or batch_snapshot.size != track_size
                or batch_snapshot.mtime != track_mtime
            ):
                warnings.append(
                    f"Pending quarantine {batch_name} entry does not match the library track; "
                    f"left untouched: {original_path}"
                )
                clean = False
                continue
            fingerprint, fingerprint_error = _fingerprint_regular_file_at(
                batch_fd,
                parts,
                str(batch_dir / relative),
                expected_identity=snapshot_identity(batch_snapshot),
            )
            if fingerprint_error is not None:
                warnings.append(
                    f"Could not verify pending quarantine {batch_name} file "
                    f"{original_path}: {fingerprint_error}; left untouched"
                )
                clean = False
                continue
            if fingerprint != track_fingerprint:
                warnings.append(
                    f"Pending quarantine {batch_name} file content does not match the library "
                    f"track; left untouched: {original_path}"
                )
                clean = False
                continue
            try:
                source_parent_fd, source_name = open_parent_and_name_fd(batch_fd, parts)
                dest_parent_fd, dest_name = open_parent_and_name_fd(root_fd, parts, create=True)
                if stat_child(dest_parent_fd, dest_name) is not None:
                    warnings.append(
                        f"Cannot roll back pending quarantine {batch_name}: "
                        f"destination already exists: {original_path}"
                    )
                    clean = False
                    continue
                with _move_context_at(
                    source_parent_fd,
                    source_name,
                    dest_parent_fd,
                    dest_name,
                    expected_source=snapshot_identity(batch_snapshot),
                ):
                    move_path(batch_dir / relative, target)
            except Exception as exc:
                warnings.append(
                    f"Could not roll back pending quarantine {batch_name} file "
                    f"{original_path}: {exc}"
                )
                clean = False
        finally:
            _close(source_parent_fd)
            _close(dest_parent_fd)
    if clean:
        extras = _collect_batch_extra_paths(batch_fd, expected_relative)
        if extras:
            warnings.append(
                f"Pending quarantine {batch_name} contains unexpected files; left in place: "
                + ", ".join(extras)
            )
            clean = False
    if clean:
        with contextlib.suppress(OSError):
            os.unlink(_MANIFEST_NAME, dir_fd=batch_fd)
        _remove_empty_subdirs_fd(batch_fd)
        if not _dir_is_empty_fd(batch_fd):
            warnings.append(
                f"Pending quarantine {batch_name} still contains unexpected files; left in place."
            )
            clean = False
    return warnings, clean


def reconcile_trash_batches_detailed(
    root: Path, db: Any, expected_root: RootIdentity | None = None
) -> tuple[list[str], bool]:
    """Reconcile quarantine batches and report unresolved pending recovery.

    Returns the warnings and whether any nonempty batch folder remains that
    could not be resolved cleanly. A folder is unresolved when it carries a
    pending quarantine or restore manifest, has no readable manifest, has an
    unknown manifest state, or could not be tied to a known quarantined or
    restored database batch because database inspection failed. Database-backed
    batches use the recorded batch state and entries as the only authority.
    Manifest entries never cause moves for those batches; manifest mismatches
    and unexpected batch files are reported as warnings. Orphan pending
    quarantine batches may only roll validated moves from quarantine back to
    their original paths. Orphan pending restore or unknown states are left
    untouched, and no reconciliation path ever moves from the library root into
    quarantine or overwrites an existing file.
    """
    warnings: list[str] = []
    root = Path(root)
    with open_verified_root(root, expected_root) as (root_fd, _identity):
        trash_fd: int | None = None
        try:
            try:
                trash_fd = open_subdir_fd(root_fd, TRASH_DIR_PARTS)
            except FileMissingError:
                return warnings, False
            except PathSafetyError as exc:
                return [f"Skipping quarantine reconciliation: {exc}"], True
            try:
                names = sorted(os.listdir(trash_fd))
            except OSError as exc:
                return [f"Could not list quarantine folder: {exc}"], True
            known_tracks: Mapping[str, _KnownTrack] = {}
            track_inspection_failed = False
            try:
                known_tracks = {
                    track.path: (track.id, track.size, track.mtime, track.fingerprint)
                    for track in db.all_tracks()
                }
            except (DatabaseError, sqlite3.Error) as exc:
                track_inspection_failed = True
                warnings.append(
                    f"Could not inspect library tracks for quarantine reconciliation: {exc}"
                )
            batch_states: dict[str, str | None] = {}
            db_failed_names: set[str] = set()
            for name in names:
                if not _BATCH_ID_PATTERN.fullmatch(name) or ".." in name:
                    warnings.append(f"Unexpected entry in quarantine folder: {name}")
                    continue
                try:
                    batch_fd = open_child_dir_fd(trash_fd, name)
                except (FileMissingError, PathSafetyError):
                    warnings.append(f"Unexpected non-folder entry in quarantine: {name}")
                    continue
                try:
                    manifest = _read_manifest_at(batch_fd)
                    try:
                        batch = db.get_trash_batch(name)
                    except (DatabaseError, sqlite3.Error) as exc:
                        warnings.append(f"Could not inspect database for quarantine {name}: {exc}")
                        if manifest is None:
                            warnings.append(
                                f"Quarantine folder {name} has no readable manifest; "
                                "left untouched."
                            )
                        else:
                            state = str(manifest.get("state") or "")
                            if state not in {
                                "pending_quarantine",
                                "quarantined",
                                "pending_restore",
                                "restored",
                            }:
                                warnings.append(
                                    f"Quarantine folder {name} has unknown manifest state "
                                    f"{state!r}; left untouched."
                                )
                        db_failed_names.add(name)
                        continue
                    batch_states[name] = batch.state if batch is not None else None
                    if manifest is None:
                        if batch is None and _dir_is_empty_fd(batch_fd):
                            _close(batch_fd)
                            batch_fd = None
                            with contextlib.suppress(OSError):
                                os.rmdir(name, dir_fd=trash_fd)
                            continue
                        warnings.append(
                            f"Quarantine folder {name} has no readable manifest; left untouched."
                        )
                        continue
                    if batch is not None:
                        entry_warnings, mismatch = _compare_manifest_entries(manifest, batch, root)
                        warnings.extend(entry_warnings)
                        state = str(manifest.get("state") or "")
                        if batch.state == "restored":
                            if state not in {"restored", "pending_restore"}:
                                warnings.append(
                                    f"Manifest state {state!r} for restored batch {name} "
                                    "does not match the database; repaired."
                                )
                            if state != "restored" or mismatch:
                                canonical = _canonical_manifest(manifest, batch, "restored")
                                warnings.extend(
                                    _write_reconciled_manifest(batch_fd, canonical, name)
                                )
                        elif batch.state == "quarantined":
                            if state == "pending_restore":
                                restore_warnings, conflicts = _reconcile_pending_restore_db(
                                    root_fd, batch_fd, batch, root
                                )
                                warnings.extend(restore_warnings)
                                if not conflicts:
                                    canonical = _canonical_manifest(manifest, batch, "quarantined")
                                    warnings.extend(
                                        _write_reconciled_manifest(batch_fd, canonical, name)
                                    )
                            else:
                                if state not in {"quarantined", "pending_quarantine"}:
                                    warnings.append(
                                        f"Manifest state {state!r} for batch {name} does not "
                                        "match the database state 'quarantined'; repaired."
                                    )
                                if state != "quarantined" or mismatch:
                                    canonical = _canonical_manifest(manifest, batch, "quarantined")
                                    warnings.extend(
                                        _write_reconciled_manifest(batch_fd, canonical, name)
                                    )
                        else:
                            warnings.append(
                                f"Batch {name} has unexpected database state "
                                f"{batch.state!r}; left untouched."
                            )
                        extras = _collect_batch_extra_paths(
                            batch_fd, {entry.relative_path for entry in batch.entries}
                        )
                        if extras:
                            warnings.append(
                                f"Quarantine batch {name} contains unexpected files; "
                                "left in place: " + ", ".join(extras)
                            )
                    else:
                        state = str(manifest.get("state") or "")
                        if state != "pending_quarantine":
                            warnings.append(
                                f"Orphan quarantine folder {name} has unexpected state "
                                f"{state!r}; left untouched."
                            )
                            continue
                        new_warnings, clean = _reconcile_pending_quarantine(
                            root_fd,
                            batch_fd,
                            manifest,
                            root,
                            name,
                            known_tracks,
                        )
                        warnings.extend(new_warnings)
                        if clean:
                            _close(batch_fd)
                            batch_fd = None
                            with contextlib.suppress(OSError):
                                os.rmdir(name, dir_fd=trash_fd)
                finally:
                    _close(batch_fd)
            unresolved_pending = track_inspection_failed
            for name in names:
                if not _BATCH_ID_PATTERN.fullmatch(name) or ".." in name:
                    continue
                check_fd: int | None = None
                try:
                    check_fd = open_child_dir_fd(trash_fd, name)
                    if _dir_is_empty_fd(check_fd):
                        continue
                    if name in db_failed_names:
                        unresolved_pending = True
                        continue
                    manifest = _read_manifest_at(check_fd)
                except (FileMissingError, PathSafetyError):
                    continue
                else:
                    if manifest is None:
                        unresolved_pending = True
                        continue
                    state = str(manifest.get("state") or "")
                    batch_state = batch_states.get(name)
                    if state not in {"quarantined", "restored"} or batch_state != state:
                        unresolved_pending = True
                finally:
                    _close(check_fd)
            return warnings, unresolved_pending
        finally:
            if trash_fd is not None:
                _close(trash_fd)
                _cleanup_empty_trash_parents(root_fd)


def reconcile_trash_batches(
    root: Path, db: Any, expected_root: RootIdentity | None = None
) -> list[str]:
    """Reconcile pending or orphan quarantine batches and return warnings."""
    warnings, _unresolved_pending = reconcile_trash_batches_detailed(root, db, expected_root)
    return warnings
