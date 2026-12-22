"""Path safety helpers.

Only paths recorded in the library database may be served or moved. Every
operation resolves and checks the path against the resolved library root and
refuses symlinks anywhere below the root. Operations open directories relative
to an already verified root directory descriptor with O_NOFOLLOW so a parent
folder cannot be swapped for a symlink between validation and use.
"""

from __future__ import annotations

import errno
import os
import stat
from collections.abc import Generator, Sequence
from contextlib import contextmanager
from pathlib import Path

from wavetwin.domain import (
    FileChangedError,
    FileMissingError,
    FileSnapshot,
    InvalidLibraryRoot,
    PathSafetyError,
)

TRASH_DIR_PARTS = (".wavetwin", "trash")
RootIdentity = tuple[int, int]
FileIdentity = tuple[int, int, int, int]

_O_DIRECTORY = getattr(os, "O_DIRECTORY", 0)
_O_NOFOLLOW = getattr(os, "O_NOFOLLOW", 0)
_O_CLOEXEC = getattr(os, "O_CLOEXEC", 0)
_DIR_OPEN_FLAGS = os.O_RDONLY | _O_DIRECTORY | _O_NOFOLLOW | _O_CLOEXEC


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


def verify_library_root(
    root: str | Path, expected_identity: RootIdentity | None = None
) -> RootIdentity:
    """Validate that the library root is a real, resolved directory.

    Rejects a missing folder, a symlink at the root path, a path containing a
    symlink component, a non-directory, and a folder whose device/inode differs
    from the identity captured when the library was opened.
    """
    root_path = Path(root)
    try:
        info = os.lstat(root_path)
    except FileNotFoundError as exc:
        raise FileMissingError(f"Library folder is missing: {root_path}") from exc
    except OSError as exc:
        raise PathSafetyError(
            f"Cannot inspect the library folder {root_path}: {exc.strerror or exc}"
        ) from exc
    if stat.S_ISLNK(info.st_mode):
        raise PathSafetyError(f"Library folder is a symbolic link: {root_path}")
    if not stat.S_ISDIR(info.st_mode):
        raise PathSafetyError(f"Library folder is not a directory: {root_path}")
    try:
        resolved = root_path.resolve(strict=True)
    except (OSError, RuntimeError) as exc:
        raise PathSafetyError(f"Cannot resolve the library folder {root_path}.") from exc
    if resolved != root_path.absolute():
        raise PathSafetyError(f"The library folder path no longer resolves to itself: {root_path}")
    identity = (info.st_dev, info.st_ino)
    if expected_identity is not None and identity != expected_identity:
        raise PathSafetyError(f"The library folder was replaced after it was opened: {root_path}")
    return identity


@contextmanager
def open_verified_root(
    root: str | Path, expected_identity: RootIdentity | None = None
) -> Generator[tuple[int, RootIdentity]]:
    """Open the verified library root and yield its directory descriptor."""
    root_path = Path(root)
    identity = verify_library_root(root_path, expected_identity)
    try:
        fd = os.open(root_path, _DIR_OPEN_FLAGS)
    except OSError as exc:
        raise PathSafetyError(
            f"Cannot open the library folder {root_path}: {exc.strerror or exc}"
        ) from exc
    try:
        opened = os.fstat(fd)
        if not stat.S_ISDIR(opened.st_mode) or (opened.st_dev, opened.st_ino) != identity:
            raise PathSafetyError(f"The library folder changed while it was opened: {root_path}")
        yield fd, identity
    finally:
        os.close(fd)


def _validate_component(component: str) -> None:
    if not component or component in {".", ".."} or "/" in component or "\x00" in component:
        raise PathSafetyError(f"Unsafe path component: {component!r}")


def open_subdir_fd(
    base_fd: int,
    parts: Sequence[str],
    *,
    create: bool = False,
    created: list[tuple[str, ...]] | None = None,
    prefix: tuple[str, ...] = (),
) -> int:
    """Open a directory relative to base_fd without following symlinks.

    Each component is opened with O_DIRECTORY | O_NOFOLLOW. With create=True,
    missing components are created and recorded in created (prefixed with
    prefix) so callers can remove folders they created during rollback.
    """
    current_fd = os.dup(base_fd)
    walked: list[str] = []
    try:
        for component in parts:
            _validate_component(component)
            walked.append(component)
            try:
                next_fd = os.open(component, _DIR_OPEN_FLAGS, dir_fd=current_fd)
            except FileNotFoundError:
                if not create:
                    raise FileMissingError(f"Folder is missing: {'/'.join(walked)}") from None
                try:
                    os.mkdir(component, 0o755, dir_fd=current_fd)
                except FileExistsError:
                    pass
                else:
                    if created is not None:
                        created.append(tuple(prefix) + tuple(walked))
                try:
                    next_fd = os.open(component, _DIR_OPEN_FLAGS, dir_fd=current_fd)
                except OSError as exc:
                    raise PathSafetyError(
                        f"Could not open folder {'/'.join(walked)}: {exc.strerror or exc}"
                    ) from exc
            except OSError as exc:
                label = "/".join((*prefix, *walked))
                raise PathSafetyError(
                    f"Refusing symlink or non-folder {label}: {exc.strerror or exc}"
                ) from exc
            os.close(current_fd)
            current_fd = next_fd
        return current_fd
    except BaseException:
        os.close(current_fd)
        raise


def open_child_dir_fd(parent_fd: int, name: str, *, create: bool = False) -> int:
    """Open one child directory without following a symlink."""
    _validate_component(name)
    if create:
        try:
            os.mkdir(name, 0o755, dir_fd=parent_fd)
        except FileExistsError:
            pass
        except OSError as exc:
            raise PathSafetyError(f"Could not create folder {name}: {exc.strerror or exc}") from exc
    try:
        return os.open(name, _DIR_OPEN_FLAGS, dir_fd=parent_fd)
    except FileNotFoundError as exc:
        raise FileMissingError(f"Folder is missing: {name}") from exc
    except OSError as exc:
        raise PathSafetyError(
            f"Refusing symlink or non-folder {name}: {exc.strerror or exc}"
        ) from exc


def create_child_dir_fd(parent_fd: int, name: str) -> int:
    """Create a fresh directory and open it, failing if it already exists."""
    _validate_component(name)
    try:
        os.mkdir(name, 0o755, dir_fd=parent_fd)
    except FileExistsError as exc:
        raise FileExistsError(name) from exc
    except OSError as exc:
        raise PathSafetyError(f"Could not create folder {name}: {exc.strerror or exc}") from exc
    try:
        return os.open(name, _DIR_OPEN_FLAGS, dir_fd=parent_fd)
    except OSError as exc:
        raise PathSafetyError(
            f"Could not open created folder {name}: {exc.strerror or exc}"
        ) from exc


def stat_child(parent_fd: int, name: str) -> os.stat_result | None:
    """Return lstat-like status for one child without following symlinks."""
    try:
        return os.stat(name, dir_fd=parent_fd, follow_symlinks=False)
    except FileNotFoundError:
        return None
    except OSError as exc:
        raise PathSafetyError(f"Cannot inspect {name}: {exc.strerror or exc}") from exc


def open_parent_and_name_fd(
    root_fd: int,
    parts: Sequence[str],
    *,
    create: bool = False,
    created: list[tuple[str, ...]] | None = None,
) -> tuple[int, str]:
    """Open the parent directory for a validated relative path."""
    if not parts:
        raise PathSafetyError("Empty relative path.")
    parent_fd = open_subdir_fd(
        root_fd,
        parts[:-1],
        create=create,
        created=created,
        prefix=(),
    )
    return parent_fd, parts[-1]


def open_regular_file_fd(root_fd: int, parts: Sequence[str], display_path: str) -> int:
    """Open an existing regular non-symlink file beneath root_fd."""
    if not parts:
        raise PathSafetyError("Empty relative path.")
    parent_fd = open_subdir_fd(root_fd, parts[:-1])
    try:
        flags = os.O_RDONLY | _O_NOFOLLOW | _O_CLOEXEC
        try:
            fd = os.open(parts[-1], flags, dir_fd=parent_fd)
        except FileNotFoundError as exc:
            raise FileMissingError(f"File or folder is missing: {display_path}") from exc
        except OSError as exc:
            if exc.errno == errno.ELOOP:
                raise PathSafetyError(f"Refusing symlink: {display_path}") from exc
            raise PathSafetyError(f"Cannot open {display_path}: {exc.strerror or exc}") from exc
    finally:
        os.close(parent_fd)
    try:
        info = os.fstat(fd)
        if stat.S_ISLNK(info.st_mode):
            raise PathSafetyError(f"Refusing symlink: {display_path}")
        if not stat.S_ISREG(info.st_mode):
            raise PathSafetyError(f"Not a regular file: {display_path}")
        return fd
    except BaseException:
        os.close(fd)
        raise


def snapshot_from_stat(
    path: str, info: os.stat_result, *, display_path: str | None = None
) -> FileSnapshot:
    """Build a FileSnapshot from an lstat-like stat result."""
    label = display_path or path
    if stat.S_ISLNK(info.st_mode):
        raise PathSafetyError(f"Refusing symlink: {label}")
    if not stat.S_ISREG(info.st_mode):
        raise PathSafetyError(f"Not a regular file: {label}")
    return FileSnapshot(
        path=path,
        size=info.st_size,
        mtime=info.st_mtime,
        device=info.st_dev,
        inode=info.st_ino,
        mtime_ns=info.st_mtime_ns,
    )


def snapshot_identity(snapshot: FileSnapshot) -> FileIdentity:
    """Return the device, inode, size and nanosecond mtime of a snapshot."""
    return (snapshot.device, snapshot.inode, snapshot.size, snapshot.mtime_ns)


def snapshot_from_fd(fd: int, display_path: str) -> FileSnapshot:
    """Return a regular-file snapshot for an open file descriptor."""
    try:
        info = os.fstat(fd)
    except OSError as exc:
        raise PathSafetyError(
            f"Cannot inspect open file {display_path}: {exc.strerror or exc}"
        ) from exc
    return snapshot_from_stat(display_path, info, display_path=display_path)


@contextmanager
def open_verified_file(
    root: str | Path,
    path: str | Path,
    *,
    expected_root: RootIdentity | None = None,
) -> Generator[tuple[int, FileSnapshot]]:
    """Open a regular non-symlink file beneath the verified library root.

    The opened descriptor is the authoritative object for external audio tools.
    Callers can stat it again before and after tool execution and compare the
    library path with the returned snapshot before relying on the result.
    """
    root_path = Path(root)
    relative = relative_path_for(root_path, path)
    parts = validate_relative_path(relative)
    display = str(root_path.joinpath(*parts))
    with open_verified_root(root_path, expected_root) as (root_fd, _identity):
        fd = open_regular_file_fd(root_fd, parts, display)
        try:
            yield fd, snapshot_from_fd(fd, display)
        finally:
            os.close(fd)


def verify_open_file_unchanged(
    fd: int, expected: FileSnapshot, display_path: str | None = None
) -> FileSnapshot:
    """Verify the open file descriptor still matches its captured identity."""
    label = display_path or expected.path
    current = snapshot_from_fd(fd, label)
    if snapshot_identity(current) != snapshot_identity(expected):
        raise FileChangedError(f"The file changed while it was being verified: {label}")
    return current


def verify_path_matches_snapshot(
    root: str | Path,
    path: str | Path,
    expected: FileSnapshot,
    *,
    expected_root: RootIdentity | None = None,
) -> FileSnapshot:
    """Verify the pathname still resolves to the validated regular file."""
    label = expected.path or str(path)
    current = inspect_file_under_root(Path(root), path, expected_root=expected_root)
    if snapshot_identity(current) != snapshot_identity(expected):
        raise FileChangedError(f"The file changed while it was being verified: {label}")
    return current


def inspect_beneath_root_fd(root_fd: int, parts: Sequence[str], display_path: str) -> FileSnapshot:
    """Inspect a regular, non-symlink file beneath an open root descriptor."""
    parent_fd = open_subdir_fd(root_fd, parts[:-1])
    try:
        info = stat_child(parent_fd, parts[-1])
        if info is None:
            raise FileMissingError(f"File or folder is missing: {display_path}")
    finally:
        os.close(parent_fd)
    return snapshot_from_stat(display_path, info, display_path=display_path)


def inspect_file_under_root(
    root: Path,
    path: str | Path,
    *,
    expected_root: RootIdentity | None = None,
) -> FileSnapshot:
    """Validate an existing regular file under the verified library root.

    Rejects a missing or replaced library root, symlinks in every path
    component, non-regular files and paths that escape the root. Returns the
    current size, mtime and file identity for snapshot checks.
    """
    root = Path(root)
    relative = relative_path_for(root, path)
    parts = validate_relative_path(relative)
    display = str(Path(root).joinpath(*parts))
    with open_verified_root(root, expected_root) as (root_fd, _identity):
        return inspect_beneath_root_fd(root_fd, parts, display)
