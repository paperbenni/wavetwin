"""Path safety helper tests."""

from __future__ import annotations

import os
from pathlib import Path

import pytest

from wavetwin.domain import FileMissingError, InvalidLibraryRoot, PathSafetyError
from wavetwin.paths import (
    inspect_file_under_root,
    relative_path_for,
    resolve_library_root,
    safe_target_under,
    validate_relative_path,
)


def test_validate_relative_path_accepts_plain_nested_paths() -> None:
    assert validate_relative_path("song.mp3") == ("song.mp3",)
    assert validate_relative_path("artist/album/song.flac") == (
        "artist",
        "album",
        "song.flac",
    )


@pytest.mark.parametrize(
    "value",
    [
        "",
        "/etc/passwd",
        "../escape.mp3",
        "a/../../escape.mp3",
        "a//b.mp3",
        "./song.mp3",
        "a/./song.mp3",
        "a/",
        ".wavetwin/trash/x/song.mp3",
        ".hidden/song.mp3",
        "folder/.song.mp3",
        "a\x00b.mp3",
    ],
)
def test_validate_relative_path_rejects_unsafe_values(value: str) -> None:
    with pytest.raises(PathSafetyError):
        validate_relative_path(value)


def test_relative_path_for_rejects_outside_lexical_traversal_and_hidden(tmp_path: Path) -> None:
    root = (tmp_path / "music").resolve()
    root.mkdir()
    (root / "a.mp3").write_bytes(b"x")
    assert relative_path_for(root, root / "a.mp3") == "a.mp3"
    with pytest.raises(PathSafetyError):
        relative_path_for(root, tmp_path / "outside.mp3")
    with pytest.raises(PathSafetyError):
        relative_path_for(root, root / ".." / "outside.mp3")
    with pytest.raises(PathSafetyError):
        relative_path_for(root, root / ".wavetwin" / "x.mp3")
    with pytest.raises(PathSafetyError):
        relative_path_for(root, "relative/a.mp3")


def test_inspect_file_under_root_and_symlink_rejection(tmp_path: Path) -> None:
    root = (tmp_path / "music").resolve()
    root.mkdir()
    (root / "folder").mkdir()
    file_path = root / "folder" / "song.mp3"
    file_path.write_bytes(b"content")
    snapshot = inspect_file_under_root(root, file_path)
    assert snapshot.path == str(file_path)
    assert snapshot.size == 7
    assert snapshot.mtime == os.lstat(file_path).st_mtime
    # Symlinked file is refused.
    link_file = root / "link.mp3"
    link_file.symlink_to(file_path)
    with pytest.raises(PathSafetyError, match="symlink"):
        inspect_file_under_root(root, link_file)
    # Symlinked parent folder is refused.
    link_dir = root / "linked-folder"
    link_dir.symlink_to(root / "folder", target_is_directory=True)
    with pytest.raises(PathSafetyError, match="symlink"):
        inspect_file_under_root(root, link_dir / "song.mp3")
    # Folder instead of regular file is refused.
    with pytest.raises(PathSafetyError, match="regular file"):
        inspect_file_under_root(root, root / "folder")
    # Missing file raises FileMissingError (a PathSafetyError).
    with pytest.raises(FileMissingError):
        inspect_file_under_root(root, root / "missing.mp3")
    # Path outside root is refused.
    outside = tmp_path / "outside.mp3"
    outside.write_bytes(b"x")
    with pytest.raises(PathSafetyError):
        inspect_file_under_root(root, outside)


def test_safe_target_under_joins_validated_parts(tmp_path: Path) -> None:
    root = tmp_path / "music"
    assert safe_target_under(root, "a/b.mp3") == root / "a" / "b.mp3"
    with pytest.raises(PathSafetyError):
        safe_target_under(root, "../escape.mp3")


def test_resolve_library_root_requires_existing_directory(tmp_path: Path) -> None:
    root = tmp_path / "music"
    root.mkdir()
    assert resolve_library_root(root) == root.resolve()
    link = tmp_path / "link"
    link.symlink_to(root, target_is_directory=True)
    assert resolve_library_root(link) == root.resolve()
    file_path = tmp_path / "file.txt"
    file_path.write_text("x")
    with pytest.raises(InvalidLibraryRoot):
        resolve_library_root(file_path)
    with pytest.raises(InvalidLibraryRoot):
        resolve_library_root(tmp_path / "missing")
