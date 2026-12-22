"""Path safety helpers.

Only paths recorded in the library database may be served or moved. Every
operation resolves and checks the path against the resolved library root and
refuses symlinks anywhere below the root.
"""

from __future__ import annotations

import os
import stat
from pathlib import Path

from wavetwin.domain import (
    FileMissingError,
    FileSnapshot,
    InvalidLibraryRoot,
    PathSafetyError,
)

TRASH_DIR_PARTS = (".wavetwin", "trash")


def resolve_library_root(root: str | Path) -> Path:
    """Resolve and validate a library folder."""
    candidate = Path(root).expanduser()
    try:
        resolved = candidate.resolve(strict=True)
    except (OSError, RuntimeError) as exc:
        raise InvalidLibraryRoot(f"Library folder not found: {candidate}") from exc
    if not resolved.is_dir():
        raise InvalidLibraryRoot(f"Not a folder: {resolved}")
    return resolved


def validate_relative_path(relative: str) -> tuple[str, ...]:
    """Validate a relative path stored for trash and restore operations.

    Rejects absolute paths, empty or dot components, parent traversal, hidden
    components (including the special .wavetwin folder), and NUL bytes.
    """
    if not relative or "\x00" in relative:
        raise PathSafetyError("Empty or invalid relative path.")
    if relative.startswith("/"):
        raise PathSafetyError(f"Absolute relative path is not allowed: {relative}")
    parts = tuple(relative.split("/"))
    for part in parts:
        if part in {"", ".", ".."}:
            raise PathSafetyError(f"Unsafe relative path: {relative}")
        if part.startswith("."):
            raise PathSafetyError(f"Hidden path component is not allowed: {relative}")
    return parts


def relative_path_for(root: Path, path: str | Path) -> str:
    """Return the safe POSIX relative path for a path inside the library root."""
    root = Path(root)
    candidate = Path(path)
    if not candidate.is_absolute():
        raise PathSafetyError(f"Path is not absolute: {path}")
    try:
        relative = candidate.relative_to(root)
    except ValueError as exc:
        raise PathSafetyError(f"Path is outside the library root: {path}") from exc
    relative_text = relative.as_posix()
    validate_relative_path(relative_text)
    return relative_text


def safe_target_under(root: Path, relative: str) -> Path:
    """Join a validated relative path onto the library root without resolving symlinks."""
    parts = validate_relative_path(relative)
    return Path(root).joinpath(*parts)


def _lstat_component(path: Path, display_path: str) -> os.stat_result:
    try:
        return os.lstat(path)
    except FileNotFoundError as exc:
        raise FileMissingError(f"File or folder is missing: {display_path}") from exc
    except OSError as exc:
        raise PathSafetyError(f"Cannot inspect {display_path}: {exc.strerror or exc}") from exc


def inspect_file_under_root(root: Path, path: str | Path) -> FileSnapshot:
    """Validate an existing regular file under the resolved library root.

    Rejects symlinks in every path component, non-regular files and paths that
    escape the root. Returns the current size and mtime for snapshot checks.
    """
    relative = relative_path_for(root, path)
    parts = relative.split("/")
    current = Path(root)
    for part in parts[:-1]:
        current = current / part
        stat_result = _lstat_component(current, str(path))
        if stat.S_ISLNK(stat_result.st_mode):
            raise PathSafetyError(f"Refusing symlink in path: {path}")
        if not stat.S_ISDIR(stat_result.st_mode):
            raise PathSafetyError(f"Path component is not a folder: {current}")
    leaf = current / parts[-1]
    stat_result = _lstat_component(leaf, str(path))
    if stat.S_ISLNK(stat_result.st_mode):
        raise PathSafetyError(f"Refusing symlink: {path}")
    if not stat.S_ISREG(stat_result.st_mode):
        raise PathSafetyError(f"Not a regular file: {path}")
    return FileSnapshot(path=str(leaf), size=stat_result.st_size, mtime=stat_result.st_mtime)
