"""Regression tests for third-pass audit residuals R10 to R12."""

from __future__ import annotations

import json
import os
import sqlite3
from pathlib import Path
from typing import Any

import pytest

from tests.helpers import SeedSpec, make_wav, seed_library
from wavetwin.audio import AudioMetadata, fingerprint_file, missing_audio_tools
from wavetwin.domain import AudioProcessingError, DatabaseError
from wavetwin.library import LibraryManager, LibraryService

requires_audio_tools = pytest.mark.skipif(
    bool(missing_audio_tools()), reason="fpcalc or ffprobe is not installed"
)

FP = (1, 2, 3, 4, 5)
OTHER_FP = (9, 8, 7, 6, 5)


def make_library(
    tmp_path: Path,
    specs: list[SeedSpec] | None = None,
    *,
    root_name: str = "music",
    data_name: str = "data",
) -> tuple[LibraryManager, LibraryService, dict[str, int]]:
    manager = LibraryManager(tmp_path / data_name)
    if specs is None:
        specs = [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ]
    service, ids = seed_library(manager, tmp_path / root_name, specs)
    return manager, service, ids


def file_map(root: Path) -> dict[str, bytes]:
    result: dict[str, bytes] = {}
    for path in sorted(root.rglob("*")):
        if path.is_file() and ".wavetwin" not in path.parts:
            result[path.relative_to(root).as_posix()] = path.read_bytes()
    return result


def fresh_metadata(path: str | Path) -> AudioMetadata:
    target = Path(os.readlink(str(path))) if str(path).startswith("/proc/self/fd/") else Path(path)
    return AudioMetadata(
        filename=target.name,
        duration=10.0,
        bitrate=128_000,
        sample_rate=44_100,
        codec="mp3",
    )


def archived_count(db_path: Path, first: int, second: int) -> int:
    connection = sqlite3.connect(db_path)
    row = connection.execute(
        "SELECT COUNT(*) FROM archived_false_positives WHERE track_a = ? AND track_b = ?",
        (min(first, second), max(first, second)),
    ).fetchone()
    connection.close()
    assert row is not None
    return int(row[0])


def _quarantine_real_copy(
    tmp_path: Path,
) -> tuple[LibraryManager, LibraryService, str, dict[str, int]]:
    root = tmp_path / "music"
    root.mkdir(parents=True, exist_ok=True)
    specs: list[SeedSpec] = []
    for name in ("keeper.wav", "copy.wav"):
        path = make_wav(root / name, seconds=4.0, freq=220.0)
        fingerprint, _duration = fingerprint_file(path)
        specs.append(
            SeedSpec(
                name,
                fingerprint,
                duration=4.0,
                bitrate=1_411_200,
                sample_rate=44_100,
                codec="pcm_s16le",
                content=path.read_bytes(),
            )
        )
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(manager, root, specs)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.wav"])
    result = service.confirm_plan(plan.token, plan.phrase)
    return manager, service, result.batch_id, ids


def _orphan_manifest(
    *,
    batch: str,
    root: Path,
    track_id: int,
    track_path: Path,
    relative: str,
    size: int,
    mtime: float,
    fingerprint: tuple[int, ...],
    state: str = "pending_quarantine",
) -> dict[str, Any]:
    return {
        "version": 2,
        "state": state,
        "batch_id": batch,
        "created_at": "2026-12-22T00:00:00+00:00",
        "library_root": str(root),
        "keepers": [],
        "entries": [
            {
                "track_id": track_id,
                "original_path": str(track_path),
                "relative_path": relative,
                "filename": track_path.name,
                "size": size,
                "mtime": mtime,
                "duration": 4.0,
                "fingerprint": list(fingerprint),
                "bitrate": 1_411_200,
                "sample_rate": 44_100,
                "codec": "pcm_s16le",
                "title": "",
                "artist": "",
                "album": "",
            }
        ],
    }


# R10 ------------------------------------------------------------------------


def test_scan_reconciles_pending_quarantine_before_discovery(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    root = service.root
    before = file_map(root)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    original_record = service.db.record_trash_batch
    original_get = service.db.get_trash_batch

    def failing_record(batch: Any) -> None:
        raise DatabaseError("simulated record failure")

    def failing_get(batch_id: str) -> Any:
        raise DatabaseError("simulated read failure")

    monkeypatch.setattr(service.db, "record_trash_batch", failing_record)
    monkeypatch.setattr(service.db, "get_trash_batch", failing_get)
    with pytest.raises(DatabaseError):
        service.confirm_plan(plan.token, plan.phrase)

    trash_dir = root / ".wavetwin" / "trash"
    batch_dirs = list(trash_dir.iterdir())
    assert len(batch_dirs) == 1
    batch_dir = batch_dirs[0]
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    assert manifest["state"] == "pending_quarantine"
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    assert len(service.db.all_tracks()) == 3
    assert service.list_trash_batches() == []

    monkeypatch.setattr(service.db, "record_trash_batch", original_record)
    monkeypatch.setattr(service.db, "get_trash_batch", original_get)
    service.start_scan()
    service.wait_for_scan(10.0)
    progress = service.scan_progress()
    assert progress.phase == "done", progress.message
    outcome = service.last_scan_outcome()
    assert outcome is not None
    assert (outcome.added, outcome.changed, outcome.pruned) == (0, 0, 0)
    assert service.reconcile_warnings() == ()
    assert file_map(root) == before
    assert len(service.db.all_tracks()) == 3
    assert service.list_trash_batches() == []
    assert not (root / ".wavetwin").exists()


def test_scan_aborts_when_pending_quarantine_db_read_still_fails(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    root = service.root
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    original_get = service.db.get_trash_batch

    def failing_record(batch: Any) -> None:
        raise DatabaseError("simulated record failure")

    def failing_get(batch_id: str) -> Any:
        raise DatabaseError("simulated read failure")

    monkeypatch.setattr(service.db, "record_trash_batch", failing_record)
    monkeypatch.setattr(service.db, "get_trash_batch", failing_get)
    with pytest.raises(DatabaseError):
        service.confirm_plan(plan.token, plan.phrase)
    batch_dir = next((root / ".wavetwin" / "trash").iterdir())
    manifest_path = batch_dir / "manifest.json"
    assert json.loads(manifest_path.read_text())["state"] == "pending_quarantine"
    assert len(service.db.all_tracks()) == 3

    service.start_scan()
    service.wait_for_scan(10.0)
    progress = service.scan_progress()
    assert progress.phase == "failed"
    assert "quarantine" in progress.message.lower()
    assert "pending" in progress.message.lower()
    warnings = service.reconcile_warnings()
    assert warnings
    assert any("Could not inspect database for quarantine" in warning for warning in warnings)
    assert len(service.db.all_tracks()) == 3
    assert not (root / "copy2.ogg").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert service.list_trash_batches() == []

    monkeypatch.setattr(service.db, "get_trash_batch", original_get)
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert len(reloaded.db.all_tracks()) == 3
    assert (root / "copy2.ogg").exists()
    assert (root / "low" / "copy1.mp3").exists()
    assert not batch_dir.exists()
    assert not (root / ".wavetwin").exists()
    assert reloaded.list_trash_batches() == []
    reloaded.start_scan()
    reloaded.wait_for_scan(10.0)
    assert reloaded.scan_progress().phase == "done"


# R11 ------------------------------------------------------------------------


@requires_audio_tools
def test_reconcile_forged_pending_restore_leaves_root_file_untouched(tmp_path: Path) -> None:
    _manager, service, batch_id, _ids = _quarantine_real_copy(tmp_path)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    batch_copy = batch_dir / "copy.wav"
    entry = service.list_trash_batches()[0].entries[0]
    original_ns = os.lstat(batch_copy).st_mtime_ns
    original_bytes = batch_copy.read_bytes()
    batch_copy.unlink()
    forged = make_wav(root / "copy.wav", seconds=4.0, freq=330.0)
    os.utime(forged, ns=(original_ns, original_ns))
    forged_info = os.lstat(forged)
    assert forged_info.st_size == entry.size
    assert forged_info.st_mtime == entry.mtime
    forged_bytes = forged.read_bytes()
    assert forged_bytes != original_bytes
    manifest_path = batch_dir / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    manifest["state"] = "pending_restore"
    manifest_path.write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("content does not match" in warning for warning in warnings)
    assert forged.read_bytes() == forged_bytes
    assert not batch_copy.exists()
    assert reloaded.list_trash_batches()[0].state == "quarantined"
    assert json.loads(manifest_path.read_text())["state"] == "pending_restore"


@requires_audio_tools
def test_reconcile_genuine_pending_restore_rolls_back_with_real_fpcalc(
    tmp_path: Path,
) -> None:
    _manager, service, batch_id, _ids = _quarantine_real_copy(tmp_path)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    batch_copy = batch_dir / "copy.wav"
    original_bytes = batch_copy.read_bytes()
    target = root / "copy.wav"
    os.rename(batch_copy, target)
    manifest_path = batch_dir / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    manifest["state"] = "pending_restore"
    manifest_path.write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert not target.exists()
    assert batch_copy.read_bytes() == original_bytes
    assert reloaded.list_trash_batches()[0].state == "quarantined"
    assert json.loads(manifest_path.read_text())["state"] == "quarantined"


@requires_audio_tools
def test_reconcile_forged_orphan_pending_quarantine_leaves_file_untouched(
    tmp_path: Path,
) -> None:
    manager = LibraryManager(tmp_path / "data")
    root = tmp_path / "music"
    root.mkdir(parents=True)
    original_path = make_wav(root / "track.wav", seconds=4.0, freq=220.0)
    original_fp, _duration = fingerprint_file(original_path)
    service, ids = seed_library(
        manager,
        root,
        [
            SeedSpec(
                "track.wav",
                original_fp,
                duration=4.0,
                bitrate=1_411_200,
                sample_rate=44_100,
                codec="pcm_s16le",
                content=original_path.read_bytes(),
            )
        ],
    )
    track_id = ids["track.wav"]
    track = service.db.get_track(track_id)
    assert track is not None
    root_track = service.root / "track.wav"
    original_ns = os.lstat(root_track).st_mtime_ns
    original_bytes = root_track.read_bytes()
    root_track.unlink()
    batch = "20261222T000000Z-forged01"
    batch_dir = service.root / ".wavetwin" / "trash" / batch
    batch_dir.mkdir(parents=True)
    forged_path = make_wav(batch_dir / "track.wav", seconds=4.0, freq=330.0)
    os.utime(forged_path, ns=(original_ns, original_ns))
    forged_info = os.lstat(forged_path)
    assert forged_info.st_size == track.size
    assert forged_info.st_mtime == track.mtime
    forged_bytes = forged_path.read_bytes()
    assert forged_bytes != original_bytes
    manifest = _orphan_manifest(
        batch=batch,
        root=service.root,
        track_id=track_id,
        track_path=root_track,
        relative="track.wav",
        size=track.size,
        mtime=track.mtime,
        fingerprint=track.fingerprint,
    )
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("content does not match" in warning for warning in warnings)
    assert forged_path.read_bytes() == forged_bytes
    assert not root_track.exists()
    assert (batch_dir / "manifest.json").exists()
    assert reloaded.list_trash_batches() == []


@requires_audio_tools
def test_reconcile_genuine_orphan_pending_quarantine_restores_with_real_fpcalc(
    tmp_path: Path,
) -> None:
    manager = LibraryManager(tmp_path / "data")
    root = tmp_path / "music"
    root.mkdir(parents=True)
    original_path = make_wav(root / "track.wav", seconds=4.0, freq=220.0)
    original_fp, _duration = fingerprint_file(original_path)
    service, ids = seed_library(
        manager,
        root,
        [
            SeedSpec(
                "track.wav",
                original_fp,
                duration=4.0,
                bitrate=1_411_200,
                sample_rate=44_100,
                codec="pcm_s16le",
                content=original_path.read_bytes(),
            )
        ],
    )
    track_id = ids["track.wav"]
    track = service.db.get_track(track_id)
    assert track is not None
    root_track = service.root / "track.wav"
    original_bytes = root_track.read_bytes()
    batch = "20261222T000000Z-genuine01"
    batch_dir = service.root / ".wavetwin" / "trash" / batch
    batch_dir.mkdir(parents=True)
    quarantined = batch_dir / "track.wav"
    os.rename(root_track, quarantined)
    manifest = _orphan_manifest(
        batch=batch,
        root=service.root,
        track_id=track_id,
        track_path=root_track,
        relative="track.wav",
        size=track.size,
        mtime=track.mtime,
        fingerprint=track.fingerprint,
    )
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert root_track.read_bytes() == original_bytes
    assert not batch_dir.exists()
    assert not (service.root / ".wavetwin").exists()
    assert len(reloaded.db.all_tracks()) == 1


def test_reconcile_pending_restore_rejects_missing_fingerprint(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    batch_id = service.confirm_plan(plan.token, plan.phrase).batch_id
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    batch_copy = batch_dir / "copy2.ogg"
    target = root / "copy2.ogg"
    os.rename(batch_copy, target)
    connection = sqlite3.connect(service.db.path)
    connection.execute("UPDATE trash_entries SET fingerprint = '' WHERE batch_id = ?", (batch_id,))
    connection.commit()
    connection.close()
    manifest_path = batch_dir / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    manifest["state"] = "pending_restore"
    manifest_path.write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("has no recorded fingerprint" in warning for warning in warnings)
    assert target.exists()
    assert not batch_copy.exists()
    assert json.loads(manifest_path.read_text())["state"] == "pending_restore"


def test_reconcile_pending_restore_rejects_fingerprint_tool_failure(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    batch_id = service.confirm_plan(plan.token, plan.phrase).batch_id
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    batch_copy = batch_dir / "copy2.ogg"
    target = root / "copy2.ogg"
    os.rename(batch_copy, target)
    manifest_path = batch_dir / "manifest.json"
    manifest = json.loads(manifest_path.read_text())
    manifest["state"] = "pending_restore"
    manifest_path.write_text(json.dumps(manifest))

    def failing_fingerprint(path: str | Path) -> tuple[tuple[int, ...], float]:
        raise AudioProcessingError("simulated fpcalc failure")

    monkeypatch.setattr("wavetwin.trash.fingerprint_file", failing_fingerprint)
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("Could not verify pending restore" in warning for warning in warnings)
    assert target.exists()
    assert not batch_copy.exists()


# R12 ------------------------------------------------------------------------


def test_reprocessing_legacy_restore_drops_archived_false_positive(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    fp_a = (1, 2, 3, 4, 5)
    fp_b = (11, 12, 13, 14, 15)
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("a.flac", fp_a, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", fp_a, bitrate=128_000, sample_rate=44_100),
            SeedSpec("c.flac", fp_b, bitrate=320_000, sample_rate=96_000),
            SeedSpec("d.mp3", fp_b, bitrate=128_000, sample_rate=44_100),
        ],
    )
    b_id = ids["b.mp3"]
    c_id = ids["c.flac"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    group_ab = next(
        group for group in service.analysis().groups if ids["a.flac"] in group.member_ids
    )
    plan_b = service.create_group_plan(group_ab.id, ids["a.flac"])
    batch_b = service.confirm_plan(plan_b.token, plan_b.phrase).batch_id
    assert archived_count(service.db.path, b_id, c_id) == 1
    connection = sqlite3.connect(service.db.path)
    connection.execute("UPDATE trash_entries SET fingerprint = '' WHERE batch_id = ?", (batch_b,))
    connection.commit()
    connection.close()
    service.restore_batch(batch_b)
    restored_b = next(track for track in service.db.all_tracks() if track.filename == "b.mp3")
    assert restored_b.processed is False
    assert restored_b.fingerprint == ()
    assert archived_count(service.db.path, b_id, c_id) == 1

    service.db.mark_track_processed(
        restored_b.id,
        fingerprint=fp_a,
        filename="b.mp3",
        duration=10.0,
        bitrate=128_000,
        sample_rate=44_100,
        codec="mp3",
        title="",
        artist="",
        album="",
    )
    assert archived_count(service.db.path, b_id, c_id) == 0

    group_cd = next(
        group for group in service.analysis().groups if ids["c.flac"] in group.member_ids
    )
    plan_c = service.create_group_plan(group_cd.id, ids["d.mp3"])
    batch_c = service.confirm_plan(plan_c.token, plan_c.phrase).batch_id
    service.restore_batch(batch_c)
    assert (min(b_id, c_id), max(b_id, c_id)) not in service.db.false_positive_pairs()


def test_mark_track_failed_drops_archived_false_positive(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    fp_a = (1, 2, 3, 4, 5)
    fp_b = (11, 12, 13, 14, 15)
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("a.flac", fp_a, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", fp_a, bitrate=128_000, sample_rate=44_100),
            SeedSpec("c.flac", fp_b, bitrate=320_000, sample_rate=96_000),
            SeedSpec("d.mp3", fp_b, bitrate=128_000, sample_rate=44_100),
        ],
    )
    b_id = ids["b.mp3"]
    c_id = ids["c.flac"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    group_ab = next(
        group for group in service.analysis().groups if ids["a.flac"] in group.member_ids
    )
    plan_b = service.create_group_plan(group_ab.id, ids["a.flac"])
    batch_b = service.confirm_plan(plan_b.token, plan_b.phrase).batch_id
    assert archived_count(service.db.path, b_id, c_id) == 1
    connection = sqlite3.connect(service.db.path)
    connection.execute("UPDATE trash_entries SET fingerprint = '' WHERE batch_id = ?", (batch_b,))
    connection.commit()
    connection.close()
    service.restore_batch(batch_b)
    restored_b = next(track for track in service.db.all_tracks() if track.filename == "b.mp3")
    assert archived_count(service.db.path, b_id, c_id) == 1

    service.db.mark_track_failed(restored_b.id, "simulated processing failure")
    assert archived_count(service.db.path, b_id, c_id) == 0


def test_fingerprint_mode_migration_clears_archived_false_positives(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    fp_a = (1, 2, 3, 4, 5)
    fp_b = (11, 12, 13, 14, 15)
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("a.flac", fp_a, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", fp_a, bitrate=128_000, sample_rate=44_100),
            SeedSpec("c.flac", fp_b, bitrate=320_000, sample_rate=96_000),
            SeedSpec("d.mp3", fp_b, bitrate=128_000, sample_rate=44_100),
        ],
    )
    b_id = ids["b.mp3"]
    c_id = ids["c.flac"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    group_ab = next(
        group for group in service.analysis().groups if ids["a.flac"] in group.member_ids
    )
    plan_b = service.create_group_plan(group_ab.id, ids["a.flac"])
    service.confirm_plan(plan_b.token, plan_b.phrase)
    assert archived_count(service.db.path, b_id, c_id) == 1
    service.db.set_meta("fingerprint_mode", "120s-capped")

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert archived_count(service.db.path, b_id, c_id) == 0
    assert reloaded.db.get_meta("fingerprint_mode") == "full-length-v1"
    keeper = reloaded.db.get_track(ids["a.flac"])
    assert keeper is not None
    assert keeper.processed is False
    assert keeper.fingerprint == ()
