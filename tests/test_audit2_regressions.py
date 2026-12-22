"""Regression tests for second-pass audit residuals R1 to R9."""

from __future__ import annotations

import json
import os
import sqlite3
import threading
from pathlib import Path
from typing import Any

import pytest

from tests.helpers import SeedSpec, fingerprint_csv, make_wav, seed_library
from wavetwin.audio import (
    fingerprint_file,
    missing_audio_tools,
    probe_file,
    tool_input_path,
)
from wavetwin.database import Database
from wavetwin.domain import (
    AudioMetadata,
    AudioProcessingError,
    ConfirmRejectedError,
    DiscoveredFile,
    LibraryError,
    PathSafetyError,
    ScanInProgressError,
)
from wavetwin.library import LibraryManager, LibraryService
from wavetwin.paths import open_verified_file
from wavetwin.scanner import ScanOutcome, analyze_database, run_scan

FP = (1, 2, 3, 4, 5)
OTHER_FP = (9, 8, 7, 6, 5)
requires_audio_tools = pytest.mark.skipif(
    bool(missing_audio_tools()), reason="fpcalc or ffprobe is not installed"
)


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


def fresh_metadata(path: str | Path) -> AudioMetadata:
    target = Path(os.readlink(str(path))) if str(path).startswith("/proc/self/fd/") else Path(path)
    return AudioMetadata(
        filename=target.name,
        duration=10.0,
        bitrate=128_000,
        sample_rate=44_100,
        codec="mp3",
    )


def fake_csv_fingerprint(path: str | Path) -> tuple[tuple[int, ...], float]:
    text = Path(path).read_text(encoding="utf-8")
    values = tuple(int(part.strip()) for part in text.split(",") if part.strip())
    return values, 10.0


def seed_and_quarantine(
    tmp_path: Path, fake_fpcalc: Any, *, specs: list[SeedSpec] | None = None
) -> tuple[LibraryManager, LibraryService, dict[str, int], str]:
    manager, service, ids = make_library(tmp_path, specs)
    group = service.analysis().groups[0]
    keeper = group.recommended_keeper_id
    plan = service.create_group_plan(group.id, keeper)
    result = service.confirm_plan(plan.token, plan.phrase)
    return manager, service, ids, result.batch_id


def archived_count(db_path: Path, first: int, second: int) -> int:
    connection = sqlite3.connect(db_path)
    row = connection.execute(
        "SELECT COUNT(*) FROM archived_false_positives WHERE track_a = ? AND track_b = ?",
        (min(first, second), max(first, second)),
    ).fetchone()
    connection.close()
    assert row is not None
    return int(row[0])


# R1 -------------------------------------------------------------------------


@pytest.mark.parametrize(
    "make_error",
    [lambda: KeyboardInterrupt(), lambda: RuntimeError("commit raised after write")],
    ids=["keyboard-interrupt", "runtime-error"],
)
def test_quarantine_commit_then_raise_keeps_committed_state(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch, make_error: Any
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    original = service.db.record_trash_batch
    error = make_error()

    def commit_then_raise(batch: Any) -> None:
        original(batch)
        raise error

    monkeypatch.setattr(service.db, "record_trash_batch", commit_then_raise)
    with pytest.raises(type(error)):
        service.confirm_plan(plan.token, plan.phrase)

    root = service.root
    batches = service.list_trash_batches()
    assert len(batches) == 1
    batch = batches[0]
    assert batch.state == "quarantined"
    assert len(batch.entries) == 2
    batch_dir = root / ".wavetwin" / "trash" / batch.batch_id
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    assert (root / "keeper.flac").exists()
    assert service.db.get_track(ids["copy2.ogg"]) is None
    assert service.db.get_track(ids["low/copy1.mp3"]) is None
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    assert manifest["state"] == "quarantined"
    assert service.analysis().groups == ()

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert reloaded.list_trash_batches()[0].state == "quarantined"
    assert (batch_dir / "copy2.ogg").exists()
    assert (root / "keeper.flac").exists()


@pytest.mark.parametrize(
    "make_error",
    [lambda: KeyboardInterrupt(), lambda: RuntimeError("restore raised after write")],
    ids=["keyboard-interrupt", "runtime-error"],
)
def test_restore_commit_then_raise_keeps_committed_state(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch, make_error: Any
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    original = service.db.mark_batch_restored
    error = make_error()

    def commit_then_raise(batch_id: str, entries: Any, restored_at: str) -> None:
        original(batch_id, entries, restored_at)
        raise error

    monkeypatch.setattr(service.db, "mark_batch_restored", commit_then_raise)
    with pytest.raises(type(error)):
        service.restore_batch(result.batch_id)

    root = service.root
    assert (root / "copy2.ogg").exists()
    assert (root / "low" / "copy1.mp3").exists()
    assert service.db.get_track(ids["copy2.ogg"]) is not None
    batch = service.list_trash_batches()[0]
    assert batch.state == "restored"
    manifest = json.loads(
        (root / ".wavetwin" / "trash" / result.batch_id / "manifest.json").read_text()
    )
    assert manifest["state"] == "restored"

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert reloaded.list_trash_batches()[0].state == "restored"
    assert (root / "copy2.ogg").exists()
    assert reloaded.db.get_track(ids["copy2.ogg"]) is not None


# R2 -------------------------------------------------------------------------


def test_reconcile_ignores_forged_extra_pending_restore_entry(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids, batch_id = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    os.rename(batch_dir / "copy2.ogg", root / "copy2.ogg")
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    manifest["state"] = "pending_restore"
    keeper = root / "keeper.flac"
    keeper_info = os.lstat(keeper)
    manifest["entries"].append(
        {
            "track_id": ids["keeper.flac"],
            "original_path": str(keeper),
            "relative_path": "keeper.flac",
            "filename": "keeper.flac",
            "size": keeper_info.st_size,
            "mtime": keeper_info.st_mtime,
            "duration": 10.0,
            "fingerprint": list(FP),
            "bitrate": 0,
            "sample_rate": 0,
            "codec": "flac",
            "title": "",
            "artist": "",
            "album": "",
        }
    )
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))
    keeper_bytes = keeper.read_bytes()

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert warnings
    assert any("unexpected entry" in warning and "keeper.flac" in warning for warning in warnings)
    assert keeper.read_bytes() == keeper_bytes
    assert not (batch_dir / "keeper.flac").exists()
    assert not (root / "copy2.ogg").exists()
    assert (batch_dir / "copy2.ogg").exists()
    assert reloaded.list_trash_batches()[0].state == "quarantined"
    repaired = json.loads((batch_dir / "manifest.json").read_text())
    assert repaired["state"] == "quarantined"
    assert sorted(entry["relative_path"] for entry in repaired["entries"]) == [
        "copy2.ogg",
        "low/copy1.mp3",
    ]


def test_reconcile_repairs_mismatched_manifest_state_without_moving_files(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, _ids, batch_id = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    manifest["state"] = "restored"
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("does not match the database state" in warning for warning in warnings)
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    assert reloaded.list_trash_batches()[0].state == "quarantined"
    repaired = json.loads((batch_dir / "manifest.json").read_text())
    assert repaired["state"] == "quarantined"


def test_reconcile_repairs_partial_manifest_from_database_entries(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, _ids, batch_id = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    manifest["entries"] = manifest["entries"][:1]
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("missing database entries" in warning for warning in warnings)
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    repaired = json.loads((batch_dir / "manifest.json").read_text())
    assert sorted(entry["relative_path"] for entry in repaired["entries"]) == [
        "copy2.ogg",
        "low/copy1.mp3",
    ]


def test_reconcile_reports_extra_files_in_batch_without_moving_them(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, _ids, batch_id = seed_and_quarantine(tmp_path, fake_fpcalc)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / batch_id
    stray = batch_dir / "stray.flac"
    stray.write_bytes(b"unexpected")
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("unexpected files" in warning and "stray.flac" in warning for warning in warnings)
    assert stray.read_bytes() == b"unexpected"
    assert (batch_dir / "copy2.ogg").exists()
    assert not (root / "copy2.ogg").exists()


def test_reconcile_orphan_pending_quarantine_only_rolls_back_validated_moves(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    root = service.root
    batch = "20261222T000000Z-orphan01"
    batch_dir = root / ".wavetwin" / "trash" / batch
    (batch_dir / "low").mkdir(parents=True)
    source = root / "low" / "copy1.mp3"
    destination = batch_dir / "low" / "copy1.mp3"
    original = source.read_bytes()
    info = os.lstat(source)
    os.rename(source, destination)
    keeper = root / "keeper.flac"
    keeper_bytes = keeper.read_bytes()
    forged = batch_dir / "keeper.flac"
    forged.write_bytes(b"forged copy")
    forged_info = os.lstat(forged)
    manifest = {
        "version": 2,
        "state": "pending_quarantine",
        "batch_id": batch,
        "created_at": "2026-12-22T00:00:00+00:00",
        "library_root": str(root),
        "keepers": [],
        "entries": [
            {
                "track_id": ids["low/copy1.mp3"],
                "original_path": str(source),
                "relative_path": "low/copy1.mp3",
                "filename": "copy1.mp3",
                "size": info.st_size,
                "mtime": info.st_mtime,
                "duration": 10.0,
                "fingerprint": list(FP),
                "bitrate": 0,
                "sample_rate": 0,
                "codec": "mp3",
                "title": "",
                "artist": "",
                "album": "",
            },
            {
                "track_id": ids["keeper.flac"],
                "original_path": str(keeper),
                "relative_path": "keeper.flac",
                "filename": "keeper.flac",
                "size": forged_info.st_size,
                "mtime": forged_info.st_mtime,
                "duration": 10.0,
                "fingerprint": list(FP),
                "bitrate": 0,
                "sample_rate": 0,
                "codec": "flac",
                "title": "",
                "artist": "",
                "album": "",
            },
        ],
    }
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings()
    assert source.read_bytes() == original
    assert keeper.read_bytes() == keeper_bytes
    assert forged.read_bytes() == b"forged copy"


def test_reconcile_orphan_pending_restore_never_moves_root_files_into_trash(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    root = service.root
    keeper = root / "keeper.flac"
    keeper_bytes = keeper.read_bytes()
    keeper_info = os.lstat(keeper)
    batch = "20261222T000000Z-orphan02"
    batch_dir = root / ".wavetwin" / "trash" / batch
    batch_dir.mkdir(parents=True)
    manifest = {
        "version": 2,
        "state": "pending_restore",
        "batch_id": batch,
        "created_at": "2026-12-22T00:00:00+00:00",
        "library_root": str(root),
        "keepers": [],
        "entries": [
            {
                "track_id": ids["keeper.flac"],
                "original_path": str(keeper),
                "relative_path": "keeper.flac",
                "filename": "keeper.flac",
                "size": keeper_info.st_size,
                "mtime": keeper_info.st_mtime,
                "duration": 10.0,
                "fingerprint": list(FP),
                "bitrate": 0,
                "sample_rate": 0,
                "codec": "flac",
                "title": "",
                "artist": "",
                "album": "",
            }
        ],
    }
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    warnings = reloaded.reconcile_warnings()
    assert any("pending_restore" in warning for warning in warnings)
    assert keeper.read_bytes() == keeper_bytes
    assert not (batch_dir / "keeper.flac").exists()


# R3 -------------------------------------------------------------------------


def _seed_four_track_fp_library(
    tmp_path: Path, name: str
) -> tuple[LibraryManager, LibraryService, dict[str, int]]:
    fp_a = (1, 2, 3, 4, 5)
    fp_b = (11, 12, 13, 14, 15)
    return make_library(
        tmp_path,
        [
            SeedSpec("a.flac", fp_a, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", fp_a, bitrate=128_000, sample_rate=44_100),
            SeedSpec("c.flac", fp_b, bitrate=320_000, sample_rate=96_000),
            SeedSpec("d.mp3", fp_b, bitrate=128_000, sample_rate=44_100),
        ],
        root_name=f"music-{name}",
        data_name=f"data-{name}",
    )


@pytest.mark.parametrize("restore_b_first", [True, False], ids=["b-first", "c-first"])
def test_false_positive_archive_survives_split_batches_and_repeated_cycles(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch, restore_b_first: bool
) -> None:
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    _manager, service, ids = _seed_four_track_fp_library(
        tmp_path, "b-first" if restore_b_first else "c-first"
    )
    b_id = ids["b.mp3"]
    c_id = ids["c.flac"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    analysis = service.analysis()
    group_ab = next(group for group in analysis.groups if ids["a.flac"] in group.member_ids)
    group_cd = next(group for group in analysis.groups if ids["c.flac"] in group.member_ids)
    plan_b = service.create_group_plan(group_ab.id, ids["a.flac"])
    batch_b = service.confirm_plan(plan_b.token, plan_b.phrase).batch_id
    plan_c = service.create_group_plan(group_cd.id, ids["d.mp3"])
    batch_c = service.confirm_plan(plan_c.token, plan_c.phrase).batch_id
    pair = (min(b_id, c_id), max(b_id, c_id))
    assert pair not in service.db.false_positive_pairs()
    assert archived_count(service.db.path, b_id, c_id) == 1

    first_batch, second_batch = (batch_b, batch_c) if restore_b_first else (batch_c, batch_b)
    service.restore_batch(first_batch)
    assert pair not in service.db.false_positive_pairs()
    assert archived_count(service.db.path, b_id, c_id) == 1
    service.restore_batch(second_batch)
    assert pair in service.db.false_positive_pairs()

    # Repeat quarantine and restore cycles for both endpoints.
    for _cycle in range(2):
        current = service.analysis()
        group_ab = next(group for group in current.groups if ids["a.flac"] in group.member_ids)
        plan = service.create_group_plan(group_ab.id, ids["a.flac"])
        batch = service.confirm_plan(plan.token, plan.phrase).batch_id
        assert pair not in service.db.false_positive_pairs()
        service.restore_batch(batch)
        assert pair in service.db.false_positive_pairs()
        current = service.analysis()
        group_cd = next(group for group in current.groups if ids["c.flac"] in group.member_ids)
        plan = service.create_group_plan(group_cd.id, ids["d.mp3"])
        batch = service.confirm_plan(plan.token, plan.phrase).batch_id
        assert pair not in service.db.false_positive_pairs()
        service.restore_batch(batch)
        assert pair in service.db.false_positive_pairs()


def test_reprocessed_endpoint_drops_archived_false_positive(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    _manager, service, ids = _seed_four_track_fp_library(tmp_path, "reprocessed")
    b_id = ids["b.mp3"]
    c_id = ids["c.flac"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    group_ab = next(
        group for group in service.analysis().groups if ids["a.flac"] in group.member_ids
    )
    plan = service.create_group_plan(group_ab.id, ids["a.flac"])
    batch_id = service.confirm_plan(plan.token, plan.phrase).batch_id
    assert archived_count(service.db.path, b_id, c_id) == 1
    discovered: list[DiscoveredFile] = []
    for track in service.db.all_tracks():
        info = os.lstat(track.path)
        if track.id == c_id:
            discovered.append(
                DiscoveredFile(track.path, track.filename, info.st_size + 1, info.st_mtime)
            )
        else:
            discovered.append(
                DiscoveredFile(track.path, track.filename, info.st_size, info.st_mtime)
            )
    service.db.sync_discovered(discovered)
    assert archived_count(service.db.path, b_id, c_id) == 0
    service.restore_batch(batch_id)
    assert (min(b_id, c_id), max(b_id, c_id)) not in service.db.false_positive_pairs()


def test_pruned_endpoint_drops_archived_false_positive(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    _manager, service, ids = _seed_four_track_fp_library(tmp_path, "pruned")
    b_id = ids["b.mp3"]
    c_id = ids["c.flac"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    group_ab = next(
        group for group in service.analysis().groups if ids["a.flac"] in group.member_ids
    )
    plan = service.create_group_plan(group_ab.id, ids["a.flac"])
    batch_id = service.confirm_plan(plan.token, plan.phrase).batch_id
    assert archived_count(service.db.path, b_id, c_id) == 1
    discovered = []
    for track in service.db.all_tracks():
        if track.id == c_id:
            continue
        info = os.lstat(track.path)
        discovered.append(DiscoveredFile(track.path, track.filename, info.st_size, info.st_mtime))
    service.db.sync_discovered(discovered)
    assert archived_count(service.db.path, b_id, c_id) == 0
    service.restore_batch(batch_id)
    assert (min(b_id, c_id), max(b_id, c_id)) not in service.db.false_positive_pairs()


# R4 -------------------------------------------------------------------------


def test_forget_refused_during_verify_root_window(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    manager, service, _ids = make_library(tmp_path)
    entered = threading.Event()
    release = threading.Event()
    original_verify = service._verify_root

    def blocking_verify() -> tuple[int, int]:
        entered.set()
        release.wait(5.0)
        return original_verify()

    def quick_scan(db: Any, root: Path, progress: Any = None, **kwargs: Any) -> ScanOutcome:
        analysis = analyze_database(db)
        return ScanOutcome(
            discovered=0,
            added=0,
            changed=0,
            pruned=0,
            processed=0,
            failed=0,
            groups=len(analysis.groups),
            discovery_errors=(),
            analysis=analysis,
        )

    monkeypatch.setattr(service, "_verify_root", blocking_verify)
    monkeypatch.setattr("wavetwin.library.run_scan", quick_scan)
    outcome: dict[str, str] = {}
    thread = threading.Thread(target=lambda: outcome.setdefault("scan", _start_and_label(service)))
    thread.start()
    try:
        assert entered.wait(5.0)
        assert service.is_scanning() is True
        with pytest.raises(ScanInProgressError):
            manager.forget_library(service.library_id)
        assert manager.get_library(service.library_id) is service
        assert any(entry.id == service.library_id for entry in manager.list_libraries())
    finally:
        release.set()
        thread.join(5.0)
        service.wait_for_scan(10.0)
    assert outcome["scan"] == "started"


def _start_and_label(service: LibraryService) -> str:
    service.start_scan()
    return "started"


def test_start_scan_verify_failure_clears_active_state(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    manager, service, _ids = make_library(tmp_path)

    def failing_verify() -> tuple[int, int]:
        raise PathSafetyError("simulated root failure")

    monkeypatch.setattr(service, "_verify_root", failing_verify)
    with pytest.raises(LibraryError):
        service.start_scan()
    assert service.is_scanning() is False
    assert manager.forget_library(service.library_id) is True


def test_forget_refused_while_confirm_is_validating(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    entered = threading.Event()
    release = threading.Event()
    original_validate = service._validate_plan_against_analysis

    def blocking_validate(active_plan: Any) -> Any:
        entered.set()
        release.wait(5.0)
        return original_validate(active_plan)

    monkeypatch.setattr(service, "_validate_plan_against_analysis", blocking_validate)
    outcome: dict[str, str] = {}

    def run_confirm() -> None:
        try:
            service.confirm_plan(plan.token, plan.phrase)
            outcome["confirm"] = "ok"
        except BaseException as exc:  # pragma: no cover - failure path assertion
            outcome["confirm"] = type(exc).__name__

    thread = threading.Thread(target=run_confirm)
    thread.start()
    try:
        assert entered.wait(5.0)
        with pytest.raises(ScanInProgressError):
            manager.forget_library(service.library_id)
        assert manager.get_library(service.library_id) is service
    finally:
        release.set()
        thread.join(5.0)
    assert outcome["confirm"] == "ok"
    assert manager.get_library(service.library_id) is service


# R5 -------------------------------------------------------------------------


@requires_audio_tools
def test_fpcalc_and_ffprobe_accept_proc_self_fd_paths(tmp_path: Path) -> None:
    path = make_wav(tmp_path / "tone.wav", seconds=4.0)
    with open_verified_file(tmp_path, path) as (fd, snapshot):
        assert snapshot.size == os.lstat(path).st_size
        tool_path = tool_input_path(fd, path)
        if os.path.isdir("/proc/self/fd"):
            assert tool_path == f"/proc/self/fd/{fd}"
        fingerprint, duration = fingerprint_file(tool_path)
        metadata = probe_file(tool_path)
    assert fingerprint
    assert duration > 3.0
    assert metadata.duration > 3.0
    assert metadata.sample_rate == 44_100


def test_confirm_uses_open_file_descriptor_during_pathname_swap(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    copy_path = service.root / "copy2.ogg"
    keeper_path = service.root / "keeper.flac"
    keeper_bytes = keeper_path.read_bytes()
    info = os.lstat(copy_path)
    copy_path.write_bytes(fingerprint_csv(OTHER_FP))
    os.utime(copy_path, ns=(info.st_atime_ns, info.st_mtime_ns))
    original_bytes = copy_path.read_bytes()
    monkeypatch.setattr("wavetwin.library.probe_file", fresh_metadata)
    backup = service.root / ".copy2.original.swap"
    swapped = {"done": False}

    def racing_fingerprint(tool_path: str | Path) -> tuple[tuple[int, ...], float]:
        path_text = str(tool_path)
        target = (
            Path(os.readlink(path_text))
            if path_text.startswith("/proc/self/fd/")
            else Path(path_text)
        )
        if not swapped["done"] and target == copy_path:
            swapped["done"] = True
            os.rename(copy_path, backup)
            copy_path.write_bytes(keeper_bytes)
            os.utime(copy_path, ns=(info.st_atime_ns, info.st_mtime_ns))
            try:
                return fake_csv_fingerprint(tool_path)
            finally:
                copy_path.unlink()
                os.rename(backup, copy_path)
        return fake_csv_fingerprint(tool_path)

    monkeypatch.setattr("wavetwin.library.fingerprint_file", racing_fingerprint)
    with pytest.raises(ConfirmRejectedError, match="Fresh fingerprint check failed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert swapped["done"] is True
    assert keeper_path.read_bytes() == keeper_bytes
    assert copy_path.read_bytes() == original_bytes
    assert not (service.root / ".wavetwin").exists()
    assert not backup.exists()


def test_scan_uses_open_file_descriptor_during_pathname_swap(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "music"
    root.mkdir()
    first = root / "a.wav"
    second = root / "b.wav"
    target = root / "c.wav"
    first.write_bytes(fingerprint_csv(FP))
    second.write_bytes(fingerprint_csv(OTHER_FP))
    target.write_bytes(fingerprint_csv(FP))
    target_info = os.lstat(target)
    target_bytes = target.read_bytes()
    backup = root / ".c.original.swap"
    database = Database(tmp_path / "library.db")
    database.initialize()
    discovered = []
    for path in (first, second, target):
        info = os.lstat(path)
        discovered.append(DiscoveredFile(str(path), path.name, info.st_size, info.st_mtime))
    database.sync_discovered(discovered)
    monkeypatch.setattr("wavetwin.scanner.probe_file", fresh_metadata)
    swapped = {"done": False}

    def racing_fingerprint(tool_path: str | Path) -> tuple[tuple[int, ...], float]:
        path_text = str(tool_path)
        actual = (
            Path(os.readlink(path_text))
            if path_text.startswith("/proc/self/fd/")
            else Path(path_text)
        )
        if not swapped["done"] and actual == target:
            swapped["done"] = True
            os.rename(target, backup)
            target.write_bytes(fingerprint_csv(OTHER_FP))
            os.utime(target, ns=(target_info.st_atime_ns, target_info.st_mtime_ns))
            try:
                return fake_csv_fingerprint(tool_path)
            finally:
                target.unlink()
                os.rename(backup, target)
        return fake_csv_fingerprint(tool_path)

    monkeypatch.setattr("wavetwin.scanner.fingerprint_file", racing_fingerprint)
    outcome = run_scan(database, root)
    assert swapped["done"] is True
    assert outcome.processed == 3
    assert outcome.failed == 0
    assert len(outcome.analysis.groups) == 1
    assert {track.filename for track in outcome.analysis.groups[0].tracks} == {
        "a.wav",
        "c.wav",
    }
    assert target.read_bytes() == target_bytes


def test_scan_rejects_path_swapped_to_decoy_during_fingerprint(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    root = tmp_path / "music"
    root.mkdir()
    target = root / "song.wav"
    target.write_bytes(fingerprint_csv(FP))
    target_info = os.lstat(target)
    backup = root / ".song.original.swap"
    decoy_bytes = fingerprint_csv(OTHER_FP)
    database = Database(tmp_path / "library.db")
    database.initialize()
    database.sync_discovered(
        [DiscoveredFile(str(target), target.name, target_info.st_size, target_info.st_mtime)]
    )
    monkeypatch.setattr("wavetwin.scanner.probe_file", fresh_metadata)
    swapped = {"done": False}

    def racing_fingerprint(tool_path: str | Path) -> tuple[tuple[int, ...], float]:
        path_text = str(tool_path)
        actual = (
            Path(os.readlink(path_text))
            if path_text.startswith("/proc/self/fd/")
            else Path(path_text)
        )
        if not swapped["done"] and actual == target:
            swapped["done"] = True
            os.rename(target, backup)
            target.write_bytes(decoy_bytes)
            os.utime(target, ns=(target_info.st_atime_ns, target_info.st_mtime_ns))
        return fake_csv_fingerprint(tool_path)

    monkeypatch.setattr("wavetwin.scanner.fingerprint_file", racing_fingerprint)
    outcome = run_scan(database, root)
    assert swapped["done"] is True
    assert outcome.processed == 0
    assert outcome.failed == 1
    assert database.processed_tracks() == []
    assert database.failed_tracks()[0].filename == "song.wav"
    assert target.read_bytes() == decoy_bytes
    assert backup.exists()


# R7 -------------------------------------------------------------------------


def test_restore_marks_unprocessed_when_fresh_metadata_capture_fails(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])

    def failing_probe(path: str | Path) -> AudioMetadata:
        raise AudioProcessingError("simulated ffprobe failure")

    monkeypatch.setattr("wavetwin.library.probe_file", failing_probe)
    result = service.confirm_plan(plan.token, plan.phrase)
    batch = service.list_trash_batches()[0]
    assert len(batch.entries) == 2
    assert all(entry.metadata_fresh is False for entry in batch.entries)
    assert all(entry.fingerprint == FP for entry in batch.entries)
    service.restore_batch(result.batch_id)
    restored = service.db.get_track(ids["copy2.ogg"])
    assert restored is not None
    assert restored.processed is False
    assert restored.fingerprint == FP
    assert restored.error is None
    assert any(track.id == restored.id for track in service.db.pending_tracks())


# R8 -------------------------------------------------------------------------


def test_scan_baseexception_sets_failed_progress_clears_active_and_invalidates_cache(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, _ids = make_library(tmp_path)
    assert len(service.analysis().groups) == 1
    assert service._analysis_cache is not None

    def interrupted_scan(db: Any, root: Path, progress: Any = None, **kwargs: Any) -> ScanOutcome:
        raise KeyboardInterrupt()

    monkeypatch.setattr("wavetwin.library.run_scan", interrupted_scan)
    service._scan_active = True
    service._scan_thread = threading.current_thread()
    with pytest.raises(KeyboardInterrupt):
        service._run_scan()
    assert service.is_scanning() is False
    assert service._scan_thread is None
    progress = service.scan_progress()
    assert progress.phase == "failed"
    assert progress.message == "KeyboardInterrupt"
    assert service._analysis_cache is None
