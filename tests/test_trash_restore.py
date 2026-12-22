"""Restore round-trips, conflict preflight and rollback tests."""

from __future__ import annotations

import os
import sqlite3
from pathlib import Path

import pytest

from tests.helpers import SeedSpec, seed_library
from wavetwin.domain import (
    AudioMetadata,
    DatabaseError,
    RestoreConflictError,
    RestoreError,
)
from wavetwin.library import LibraryManager, LibraryService

FP = (1, 2, 3, 4, 5)


def seed_and_quarantine(
    tmp_path: Path, fake_fpcalc
) -> tuple[LibraryManager, LibraryService, dict[str, int], str, dict[str, bytes]]:
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec(
                "low/copy1.mp3",
                FP,
                bitrate=128_000,
                sample_rate=44_100,
                title="Copy One",
                artist="Artist",
                album="Album",
            ),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    original = {
        relative: (service.root / relative).read_bytes()
        for relative in ("keeper.flac", "low/copy1.mp3", "copy2.ogg")
    }
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])

    def fake_probe(path: str | Path) -> AudioMetadata:
        path_text = str(path)
        if path_text.startswith("/proc/self/fd/"):
            target = Path(os.readlink(path_text))
        else:
            target = Path(path_text)
        relative = target.relative_to(service.root).as_posix()
        if relative == "low/copy1.mp3":
            return AudioMetadata(
                filename="copy1.mp3",
                duration=10.0,
                bitrate=128_000,
                sample_rate=44_100,
                codec="mp3",
                title="Copy One",
                artist="Artist",
                album="Album",
            )
        return AudioMetadata(
            filename=target.name,
            duration=10.0,
            bitrate=128_000,
            sample_rate=44_100,
            codec="ogg",
        )

    with pytest.MonkeyPatch.context() as patch:
        patch.setattr("wavetwin.library.probe_file", fake_probe)
        result = service.confirm_plan(plan.token, plan.phrase)
    return manager, service, ids, result.batch_id, original


def test_restore_round_trip_is_byte_identical_and_reports_restored(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids, batch_id, original = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    trash_dir = root / ".wavetwin" / "trash" / batch_id
    assert (trash_dir / "low" / "copy1.mp3").read_bytes() == original["low/copy1.mp3"]
    assert not (root / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    result = service.restore_batch(batch_id)
    assert result.restored_count == 2
    assert set(result.target_paths) == {
        str(root / "low" / "copy1.mp3"),
        str(root / "copy2.ogg"),
    }
    assert (root / "low" / "copy1.mp3").read_bytes() == original["low/copy1.mp3"]
    assert (root / "copy2.ogg").read_bytes() == original["copy2.ogg"]
    assert (root / "keeper.flac").read_bytes() == original["keeper.flac"]
    restored = service.db.get_track(ids["low/copy1.mp3"])
    assert restored is not None
    assert restored.processed is True
    assert restored.fingerprint == FP
    assert (restored.title, restored.artist, restored.album) == ("Copy One", "Artist", "Album")
    assert service.db.get_track(ids["copy2.ogg"]) is not None
    batches = service.list_trash_batches()
    assert len(batches) == 1
    assert batches[0].state == "restored"
    assert batches[0].restored_at is not None
    assert len(batches[0].entries) == 2
    assert (trash_dir / "manifest.json").exists()
    assert len(service.analysis().groups) == 1
    with pytest.raises(RestoreError, match="already been restored"):
        service.restore_batch(batch_id)


def test_restore_conflict_at_target_aborts_all_moves(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids, batch_id, original = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    conflict_path = root / "copy2.ogg"
    conflict_path.write_bytes(b"new file at original location")
    with pytest.raises(RestoreConflictError) as exc_info:
        service.restore_batch(batch_id)
    error = exc_info.value
    assert any(str(conflict_path) in line for line in error.conflicts)
    assert conflict_path.read_bytes() == b"new file at original location"
    assert not (root / "low" / "copy1.mp3").exists()
    assert (root / ".wavetwin" / "trash" / batch_id / "low" / "copy1.mp3").exists()
    assert (root / ".wavetwin" / "trash" / batch_id / "copy2.ogg").exists()
    assert service.db.get_track(ids["low/copy1.mp3"]) is None
    batch = service.list_trash_batches()[0]
    assert batch.state == "quarantined"
    # Removing the conflict allows a complete restore.
    conflict_path.unlink()
    result = service.restore_batch(batch_id)
    assert result.restored_count == 2
    assert (root / "low" / "copy1.mp3").read_bytes() == original["low/copy1.mp3"]


def test_restore_lists_multiple_target_conflicts(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, _ids, batch_id, _original = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    (root / "copy2.ogg").write_bytes(b"one")
    (root / "low" / "copy1.mp3").parent.mkdir(exist_ok=True)
    (root / "low" / "copy1.mp3").write_bytes(b"two")
    with pytest.raises(RestoreConflictError) as exc_info:
        service.restore_batch(batch_id)
    conflicts = exc_info.value.conflicts
    assert len([line for line in conflicts if "Destination already exists" in line]) == 2
    assert (root / "copy2.ogg").read_bytes() == b"one"
    assert (root / "low" / "copy1.mp3").read_bytes() == b"two"
    assert (root / ".wavetwin" / "trash" / batch_id / "copy2.ogg").exists()
    assert service.db.all_tracks()[0].filename == "keeper.flac"
    assert len(service.db.all_tracks()) == 1


def test_restore_conflict_when_path_is_still_in_database(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, _ids, batch_id, _original = seed_and_quarantine(tmp_path, fake_fpcalc)
    connection = sqlite3.connect(service.db.path)
    connection.execute(
        "INSERT INTO tracks (path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, 0)",
        (str(service.root / "copy2.ogg"), "copy2.ogg", 10, 1.0),
    )
    connection.commit()
    connection.close()
    with pytest.raises(RestoreConflictError) as exc_info:
        service.restore_batch(batch_id)
    assert any("already in the library" in line for line in exc_info.value.conflicts)
    assert not (service.root / "copy2.ogg").exists()
    assert (service.root / ".wavetwin" / "trash" / batch_id / "copy2.ogg").exists()
    connection = sqlite3.connect(service.db.path)
    connection.execute("DELETE FROM tracks WHERE path = ?", (str(service.root / "copy2.ogg"),))
    connection.commit()
    connection.close()
    assert service.restore_batch(batch_id).restored_count == 2


def test_restore_conflict_missing_or_changed_quarantine_file(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, _ids, batch_id, _original = seed_and_quarantine(tmp_path, fake_fpcalc)
    trash_file = service.root / ".wavetwin" / "trash" / batch_id / "copy2.ogg"
    trash_file.write_bytes(trash_file.read_bytes() + b"tampered")
    with pytest.raises(RestoreConflictError) as exc_info:
        service.restore_batch(batch_id)
    assert any("changed size" in line for line in exc_info.value.conflicts)
    assert not (service.root / "low" / "copy1.mp3").exists()
    trash_file.unlink()
    with pytest.raises(RestoreConflictError) as exc_info:
        service.restore_batch(batch_id)
    assert any("missing" in line.lower() for line in exc_info.value.conflicts)
    assert service.list_trash_batches()[0].state == "quarantined"


def test_restore_uses_new_id_when_original_id_is_occupied(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids, batch_id, original = seed_and_quarantine(tmp_path, fake_fpcalc)
    connection = sqlite3.connect(service.db.path)
    connection.execute(
        "INSERT INTO tracks (id, path, filename, size, mtime, processed) VALUES (?, ?, ?, ?, ?, 0)",
        (ids["low/copy1.mp3"], "/unrelated/other.mp3", "other.mp3", 1, 1.0),
    )
    connection.commit()
    connection.close()
    result = service.restore_batch(batch_id)
    assert result.restored_count == 2
    tracks = {track.path: track for track in service.db.all_tracks()}
    restored = tracks[str(service.root / "low" / "copy1.mp3")]
    assert restored.id != ids["low/copy1.mp3"]
    assert restored.fingerprint == FP
    assert (service.root / "low" / "copy1.mp3").read_bytes() == original["low/copy1.mp3"]
    assert tracks[str(service.root / "copy2.ogg")].id == ids["copy2.ogg"]


def test_restore_move_failure_rolls_back_and_cleans_created_folders(
    tmp_path: Path, fake_fpcalc, monkeypatch
) -> None:
    _manager, service, ids, batch_id, original = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    # Remove the now empty original parent folder so restore must create it.
    (root / "low").rmdir()
    original_move = __import__("wavetwin.trash", fromlist=["move_path"]).move_path
    calls = {"count": 0}

    def flaky_move(source: Path, destination: Path) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise OSError("simulated restore failure")
        original_move(source, destination)

    monkeypatch.setattr("wavetwin.trash.move_path", flaky_move)
    with pytest.raises(RestoreError, match=r"moved back|Restore failed"):
        service.restore_batch(batch_id)
    assert calls["count"] >= 3
    assert not (root / "low").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    trash = root / ".wavetwin" / "trash" / batch_id
    assert (trash / "low" / "copy1.mp3").read_bytes() == original["low/copy1.mp3"]
    assert (trash / "copy2.ogg").read_bytes() == original["copy2.ogg"]
    assert service.db.get_track(ids["low/copy1.mp3"]) is None
    assert service.list_trash_batches()[0].state == "quarantined"
    assert len(service.db.all_tracks()) == 1


def test_restore_database_failure_rolls_back_files(
    tmp_path: Path, fake_fpcalc, monkeypatch
) -> None:
    _manager, service, ids, batch_id, original = seed_and_quarantine(tmp_path, fake_fpcalc)

    def fail(self, batch_id: str, entries, restored_at: str) -> None:
        raise DatabaseError("simulated restore record failure")

    monkeypatch.setattr(service.db, "mark_batch_restored", fail.__get__(service.db))
    with pytest.raises(RestoreError, match="returned to quarantine"):
        service.restore_batch(batch_id)
    root = service.root
    assert not (root / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    trash = root / ".wavetwin" / "trash" / batch_id
    assert (trash / "low" / "copy1.mp3").read_bytes() == original["low/copy1.mp3"]
    assert (trash / "copy2.ogg").read_bytes() == original["copy2.ogg"]
    assert service.db.get_track(ids["low/copy1.mp3"]) is None
    assert service.list_trash_batches()[0].state == "quarantined"


def test_restore_unknown_batch_fails_cleanly(tmp_path: Path, fake_fpcalc) -> None:
    _manager = LibraryManager(tmp_path / "data")
    service, _ids = seed_library(
        _manager,
        tmp_path / "music",
        [SeedSpec("a.flac", FP)],
    )
    with pytest.raises(RestoreError, match="not found"):
        service.restore_batch("missing-batch")
