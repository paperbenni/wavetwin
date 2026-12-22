"""Regression tests for the independent Wave Twin audit findings 1 to 19."""

from __future__ import annotations

import json
import os
import sqlite3
import threading
from pathlib import Path
from typing import Any

import pytest

from tests.helpers import (
    SeedSpec,
    fingerprint_csv,
    make_signature_wav,
    seed_library,
)
from wavetwin.audio import fingerprint_file, missing_audio_tools
from wavetwin.database import Database
from wavetwin.domain import (
    ConfirmRejectedError,
    DatabaseError,
    DiscoveredFile,
    LibraryError,
    NoEligibleGroupsError,
    PathSafetyError,
    PlanUnavailableError,
    RemovalNotAllowedError,
    RestoreConflictError,
    RestoreError,
    ScanInProgressError,
    TrashBatch,
    TrashEntry,
    TrashError,
    WaveTwinError,
)
from wavetwin.library import LibraryManager
from wavetwin.scanner import ScanOutcome, analyze_database, run_scan
from wavetwin.similarity import fingerprint_similarity, fingerprints_direct_match

requires_audio_tools = pytest.mark.skipif(
    bool(missing_audio_tools()), reason="fpcalc or ffprobe is not installed"
)

FP = (1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
OTHER_FP = (21, 22, 23, 24, 25, 26, 27, 28, 29, 30)


def make_library(
    tmp_path: Path,
    specs: list[SeedSpec] | None = None,
    *,
    root_name: str = "music",
    data_name: str = "data",
):
    manager = LibraryManager(tmp_path / data_name)
    if specs is None:
        specs = [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ]
    service, ids = seed_library(manager, tmp_path / root_name, specs)
    return manager, service, ids


def swap_root_with_symlink(root: Path, backup: Path, outside: Path) -> None:
    root.rename(backup)
    outside.mkdir(parents=True, exist_ok=True)
    root.symlink_to(outside, target_is_directory=True)


def file_map(root: Path) -> dict[str, bytes]:
    result: dict[str, bytes] = {}
    for path in sorted(root.rglob("*")):
        if path.is_file() and ".wavetwin" not in path.parts:
            result[path.relative_to(root).as_posix()] = path.read_bytes()
    return result


# Finding 1 -----------------------------------------------------------------


@requires_audio_tools
def test_fpcalc_full_length_is_deterministic_and_separates_long_tails(tmp_path: Path) -> None:
    first = make_signature_wav(tmp_path / "first.wav", seed=1)
    second = make_signature_wav(tmp_path / "second.wav", seed=2)
    fp_first, duration_first = fingerprint_file(first)
    fp_first_again, _ = fingerprint_file(first)
    fp_second, duration_second = fingerprint_file(second)
    assert fp_first == fp_first_again
    assert len(fp_first) > 948
    assert duration_first == pytest.approx(156.0, abs=1.0)
    assert duration_second == pytest.approx(156.0, abs=1.0)
    assert fingerprint_similarity(fp_first, fp_second) < 0.80
    assert fingerprints_direct_match(fp_first, duration_first, fp_second, duration_second) is False


@requires_audio_tools
def test_real_scan_does_not_group_long_files_with_different_tails(tmp_path: Path) -> None:
    root = tmp_path / "music"
    root.mkdir()
    make_signature_wav(root / "first.wav", seed=1)
    make_signature_wav(root / "second.wav", seed=2)
    database = Database(tmp_path / "library.db")
    database.initialize()
    outcome = run_scan(database, root)
    assert outcome.processed == 2
    assert outcome.failed == 0
    assert outcome.groups == 0


@requires_audio_tools
def test_fresh_confirmation_uses_full_length_fingerprints(tmp_path: Path) -> None:
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    root = service.root
    make_signature_wav(root / "keeper.flac", seed=1)
    make_signature_wav(root / "copy2.ogg", seed=2)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    before = file_map(root)
    with pytest.raises(ConfirmRejectedError, match="Fresh fingerprint check failed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert file_map(root) == before
    assert not (root / ".wavetwin").exists()


def test_fingerprint_mode_migration_resets_old_rows_and_trash_entries(
    tmp_path: Path, fake_fpcalc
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
    service.confirm_plan(plan.token, plan.phrase)
    service.db.set_meta("fingerprint_mode", "120s-capped")

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    keeper = reloaded.db.get_track(ids["keeper.flac"])
    assert keeper is not None
    assert keeper.processed is False
    assert keeper.fingerprint == ()
    batches = reloaded.list_trash_batches()
    assert len(batches) == 1
    assert batches[0].entries[0].fingerprint == ()
    result = reloaded.restore_batch(batches[0].batch_id)
    assert result.restored_count == 1
    restored = next(track for track in reloaded.db.all_tracks() if track.filename == "copy2.ogg")
    assert restored.processed is False
    assert restored.fingerprint == ()
    assert reloaded.db.get_meta("fingerprint_mode") == "full-length-v1"


# Finding 3 -----------------------------------------------------------------


def test_keyboard_interrupt_during_quarantine_rolls_back_and_reraises(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    before = file_map(service.root)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    import wavetwin.trash as trash

    original_move = trash.move_path
    calls = {"count": 0}

    def interrupting_move(source: Path, destination: Path) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise KeyboardInterrupt()
        original_move(source, destination)

    monkeypatch.setattr(trash, "move_path", interrupting_move)
    with pytest.raises(KeyboardInterrupt):
        service.confirm_plan(plan.token, plan.phrase)
    assert calls["count"] >= 3
    assert file_map(service.root) == before
    assert not (service.root / ".wavetwin").exists()
    assert len(service.db.all_tracks()) == 3
    assert service.list_trash_batches() == []


def test_keyboard_interrupt_during_restore_rolls_back_and_reraises(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    (service.root / "low").rmdir()
    import wavetwin.trash as trash

    original_move = trash.move_path
    calls = {"count": 0}

    def interrupting_move(source: Path, destination: Path) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise KeyboardInterrupt()
        original_move(source, destination)

    monkeypatch.setattr(trash, "move_path", interrupting_move)
    with pytest.raises(KeyboardInterrupt):
        service.restore_batch(result.batch_id)
    assert calls["count"] >= 3
    root = service.root
    assert not (root / "low").exists()
    assert not (root / "copy2.ogg").exists()
    trash_dir = root / ".wavetwin" / "trash" / result.batch_id
    assert (trash_dir / "low" / "copy1.mp3").exists()
    assert (trash_dir / "copy2.ogg").exists()
    assert service.db.get_track(ids["copy2.ogg"]) is None
    assert service.list_trash_batches()[0].state == "quarantined"
    manifest = json.loads((trash_dir / "manifest.json").read_text())
    assert manifest["state"] == "quarantined"


def test_pending_manifest_is_durable_before_first_move(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    import wavetwin.trash as trash

    original_move = trash.move_path
    observed = {"pending": False}

    def inspect_then_interrupt(source: Path, destination: Path) -> None:
        if not observed["pending"]:
            manifests = list((service.root / ".wavetwin" / "trash").glob("*/manifest.json"))
            assert len(manifests) == 1
            payload = json.loads(manifests[0].read_text())
            assert payload["state"] == "pending_quarantine"
            observed["pending"] = True
            raise KeyboardInterrupt()
        original_move(source, destination)

    monkeypatch.setattr(trash, "move_path", inspect_then_interrupt)
    with pytest.raises(KeyboardInterrupt):
        service.confirm_plan(plan.token, plan.phrase)
    assert observed["pending"] is True
    assert not (service.root / ".wavetwin").exists()
    assert len(service.db.all_tracks()) == 3


def test_startup_reconciliation_rolls_back_pending_quarantine(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    batch = "20261222T000000Z-deadbeef"
    batch_dir = service.root / ".wavetwin" / "trash" / batch
    (batch_dir / "low").mkdir(parents=True)
    source = service.root / "low" / "copy1.mp3"
    destination = batch_dir / "low" / "copy1.mp3"
    original = source.read_bytes()
    info = os.lstat(source)
    os.rename(source, destination)
    manifest = {
        "version": 2,
        "state": "pending_quarantine",
        "batch_id": batch,
        "created_at": "2026-12-22T00:00:00+00:00",
        "library_root": str(service.root),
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
                "bitrate": 128_000,
                "sample_rate": 44_100,
                "codec": "mp3",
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
    assert reloaded.reconcile_warnings() == ()
    assert source.read_bytes() == original
    assert not batch_dir.exists()
    assert len(reloaded.db.all_tracks()) == 2


def test_startup_reconciliation_never_overwrites_existing_target(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    batch = "20261222T000000Z-deadbeef"
    batch_dir = service.root / ".wavetwin" / "trash" / batch
    (batch_dir / "low").mkdir(parents=True)
    source = service.root / "low" / "copy1.mp3"
    destination = batch_dir / "low" / "copy1.mp3"
    info = os.lstat(source)
    original = source.read_bytes()
    os.rename(source, destination)
    source.write_bytes(b"new user file")
    manifest = {
        "version": 2,
        "state": "pending_quarantine",
        "batch_id": batch,
        "created_at": "2026-12-22T00:00:00+00:00",
        "library_root": str(service.root),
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
            }
        ],
    }
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert source.read_bytes() == b"new user file"
    assert destination.read_bytes() == original
    assert batch_dir.exists()
    assert reloaded.reconcile_warnings()


def test_startup_reconciliation_rolls_back_pending_restore_and_finalizes_commit(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    batch_dir = service.root / ".wavetwin" / "trash" / result.batch_id
    source = batch_dir / "low" / "copy1.mp3"
    target = service.root / "low" / "copy1.mp3"
    os.rename(source, target)
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    manifest["state"] = "pending_restore"
    (batch_dir / "manifest.json").write_text(json.dumps(manifest))

    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert not target.exists()
    assert source.exists()
    assert reloaded.list_trash_batches()[0].state == "quarantined"
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "quarantined"


def test_baseexception_during_database_commit_rolls_back_files(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    before = file_map(service.root)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])

    def interrupting_commit(batch) -> None:
        raise KeyboardInterrupt()

    monkeypatch.setattr(service.db, "record_trash_batch", interrupting_commit)
    with pytest.raises(KeyboardInterrupt):
        service.confirm_plan(plan.token, plan.phrase)
    assert file_map(service.root) == before
    assert len(service.db.all_tracks()) == 3
    assert service.list_trash_batches() == []
    assert not (service.root / ".wavetwin").exists()


def test_baseexception_during_restore_database_commit_rolls_back_files(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)

    def interrupting_restore(batch_id: str, entries, restored_at: str) -> None:
        raise KeyboardInterrupt()

    monkeypatch.setattr(service.db, "mark_batch_restored", interrupting_restore)
    with pytest.raises(KeyboardInterrupt):
        service.restore_batch(result.batch_id)
    root = service.root
    assert not (root / "copy2.ogg").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    batch_dir = root / ".wavetwin" / "trash" / result.batch_id
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert service.db.get_track(ids["copy2.ogg"]) is None
    assert service.list_trash_batches()[0].state == "quarantined"
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "quarantined"


def test_keyboard_interrupt_during_manifest_finalize_keeps_committed_batch(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    import wavetwin.trash as trash

    original_write = trash._write_manifest_at
    calls = {"count": 0}

    def interrupt_finalize(fd: int, manifest: dict) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise KeyboardInterrupt()
        original_write(fd, manifest)

    monkeypatch.setattr(trash, "_write_manifest_at", interrupt_finalize)
    with pytest.raises(KeyboardInterrupt):
        service.confirm_plan(plan.token, plan.phrase)
    assert (service.root / "copy2.ogg").exists() is False
    assert service.db.get_track(ids["copy2.ogg"]) is None
    batches = service.list_trash_batches()
    assert len(batches) == 1
    batch_id = batches[0].batch_id
    batch_dir = service.root / ".wavetwin" / "trash" / batch_id
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "pending_quarantine"
    monkeypatch.setattr(trash, "_write_manifest_at", original_write)
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "quarantined"
    assert (batch_dir / "copy2.ogg").exists()
    assert reloaded.db.get_track(ids["copy2.ogg"]) is None


def test_keyboard_interrupt_during_restore_finalize_keeps_committed_restore(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    import wavetwin.trash as trash

    original_write = trash._write_manifest_at
    calls = {"count": 0}

    def interrupt_finalize(fd: int, manifest: dict) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise KeyboardInterrupt()
        original_write(fd, manifest)

    monkeypatch.setattr(trash, "_write_manifest_at", interrupt_finalize)
    with pytest.raises(KeyboardInterrupt):
        service.restore_batch(result.batch_id)
    assert (service.root / "copy2.ogg").exists()
    assert service.db.get_track(ids["copy2.ogg"]) is not None
    assert service.list_trash_batches()[0].state == "restored"
    batch_dir = service.root / ".wavetwin" / "trash" / result.batch_id
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "pending_restore"
    monkeypatch.setattr(trash, "_write_manifest_at", original_write)
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "restored"
    assert (service.root / "copy2.ogg").exists()


# Finding 4 -----------------------------------------------------------------


def test_root_symlink_swap_rejected_for_audio_scan_plan_confirm_and_restore(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids = make_library(tmp_path)
    root = service.root
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    backup = tmp_path / "music-original"
    outside = tmp_path / "outside"
    outside.mkdir()
    (outside / "keeper.flac").write_bytes(b"outside keeper")
    (outside / "copy2.ogg").write_bytes(b"outside copy")
    swap_root_with_symlink(root, backup, outside)

    with pytest.raises(PathSafetyError):
        service.audio_file_for(ids["keeper.flac"])
    with pytest.raises(LibraryError):
        service.start_scan()
    with pytest.raises(RemovalNotAllowedError):
        service.create_group_plan(group.id, ids["keeper.flac"])
    with pytest.raises(ConfirmRejectedError):
        service.confirm_plan(plan.token, plan.phrase)
    assert (outside / "keeper.flac").read_bytes() == b"outside keeper"
    assert (outside / "copy2.ogg").read_bytes() == b"outside copy"
    assert not (outside / ".wavetwin").exists()

    # Restore also refuses a swapped root without touching the symlink target.
    restore_manager = LibraryManager(tmp_path / "data2")
    restore_service, restore_ids = seed_library(
        restore_manager,
        tmp_path / "music2",
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    restore_group = restore_service.analysis().groups[0]
    restore_plan = restore_service.create_group_plan(restore_group.id, restore_ids["keeper.flac"])
    restore_result = restore_service.confirm_plan(restore_plan.token, restore_plan.phrase)
    restore_root = restore_service.root
    restore_backup = tmp_path / "music2-original"
    restore_outside = tmp_path / "outside2"
    swap_root_with_symlink(restore_root, restore_backup, restore_outside)
    with pytest.raises(RestoreError):
        restore_service.restore_batch(restore_result.batch_id)
    assert not (restore_outside / "copy2.ogg").exists()
    assert (restore_backup / ".wavetwin" / "trash" / restore_result.batch_id / "copy2.ogg").exists()
    assert restore_service.list_trash_batches()[0].state == "quarantined"


def test_replaced_real_root_directory_is_rejected(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(tmp_path)
    root = service.root
    root.rename(tmp_path / "music-original")
    root.mkdir()
    (root / "keeper.flac").write_bytes(fingerprint_csv(FP))
    with pytest.raises(PathSafetyError):
        service.audio_file_for(ids["keeper.flac"])


# Finding 5 -----------------------------------------------------------------


def test_parent_symlink_swap_before_move_aborts_without_moving(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    import wavetwin.trash as trash

    outside = tmp_path / "outside"
    (outside / "low").mkdir(parents=True)
    attacker = outside / "low" / "copy1.mp3"
    attacker.write_bytes(b"1,2,3,4,5,6,7,8,9,10")
    original_write = trash._write_manifest_at
    state = {"swapped": False}

    def swap_after_pending(fd: int, manifest: dict) -> None:
        original_write(fd, manifest)
        if not state["swapped"]:
            state["swapped"] = True
            (service.root / "low").rename(tmp_path / "held-low")
            (service.root / "low").symlink_to(outside / "low", target_is_directory=True)

    monkeypatch.setattr(trash, "_write_manifest_at", swap_after_pending)
    with pytest.raises(TrashError):
        service.confirm_plan(plan.token, plan.phrase)
    assert attacker.read_bytes() == b"1,2,3,4,5,6,7,8,9,10"
    assert (tmp_path / "held-low" / "copy1.mp3").exists()
    assert len(service.db.all_tracks()) == 3
    assert not (service.root / ".wavetwin").exists()


def test_source_replacement_between_verification_and_move_aborts(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    import wavetwin.trash as trash

    source = service.root / "copy2.ogg"
    original_info = os.lstat(source)
    original_write = trash._write_manifest_at
    state = {"done": False}

    def replace_source(fd: int, manifest: dict) -> None:
        original_write(fd, manifest)
        if not state["done"]:
            state["done"] = True
            temporary = service.root / ".replacement.tmp"
            temporary.write_bytes(source.read_bytes())
            os.utime(
                temporary,
                ns=(original_info.st_atime_ns, original_info.st_mtime_ns),
            )
            os.replace(temporary, source)

    monkeypatch.setattr(trash, "_write_manifest_at", replace_source)
    with pytest.raises(TrashError, match="changed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert os.lstat(source).st_ino != original_info.st_ino
    assert (service.root / "low" / "copy1.mp3").exists()
    assert (service.root / "keeper.flac").exists()
    assert len(service.db.all_tracks()) == 3
    assert not (service.root / ".wavetwin").exists()


def test_keeper_replacement_after_fpcalc_aborts_before_commit(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    import wavetwin.trash as trash

    keeper = service.root / "keeper.flac"
    info = os.lstat(keeper)
    original_write = trash._write_manifest_at
    state = {"done": False}

    def replace_keeper(fd: int, manifest: dict) -> None:
        original_write(fd, manifest)
        if not state["done"]:
            state["done"] = True
            temporary = service.root / ".keeper-replacement.tmp"
            temporary.write_bytes(keeper.read_bytes())
            os.utime(temporary, ns=(info.st_atime_ns, info.st_mtime_ns))
            os.replace(temporary, keeper)

    monkeypatch.setattr(trash, "_write_manifest_at", replace_keeper)
    with pytest.raises(TrashError, match="moved back"):
        service.confirm_plan(plan.token, plan.phrase)
    assert (service.root / "copy2.ogg").exists()
    assert (service.root / "low" / "copy1.mp3").exists()
    assert len(service.db.all_tracks()) == 3
    assert service.list_trash_batches() == []


def test_restore_race_never_overwrites_target_and_rolls_back_other_files(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    (service.root / "low").rmdir()
    import wavetwin.trash as trash

    original_move = trash.move_path
    calls = {"count": 0}
    attacker_path: dict[str, Path] = {}

    def racing_move(source: Path, destination: Path) -> None:
        calls["count"] += 1
        if calls["count"] == 1:
            Path(destination).write_bytes(b"attacker file")
            attacker_path["path"] = Path(destination)
        original_move(source, destination)

    monkeypatch.setattr(trash, "move_path", racing_move)
    with pytest.raises(RestoreConflictError) as exc_info:
        service.restore_batch(result.batch_id)
    assert calls["count"] >= 1
    assert any("Destination already exists" in line for line in exc_info.value.conflicts)
    target = attacker_path["path"]
    assert target.read_bytes() == b"attacker file"
    batch_dir = service.root / ".wavetwin" / "trash" / result.batch_id
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    assert service.db.get_track(ids["copy2.ogg"]) is None
    assert service.list_trash_batches()[0].state == "quarantined"
    assert json.loads((batch_dir / "manifest.json").read_text())["state"] == "quarantined"


def test_move_path_never_replaces_existing_destination(tmp_path: Path) -> None:
    import wavetwin.trash as trash

    source = tmp_path / "source.mp3"
    destination = tmp_path / "destination.mp3"
    source.write_bytes(b"source")
    destination.write_bytes(b"destination")
    with pytest.raises(FileExistsError):
        trash.move_path(source, destination)
    assert source.read_bytes() == b"source"
    assert destination.read_bytes() == b"destination"


# Finding 6 -----------------------------------------------------------------


def test_false_positive_pairs_survive_quarantine_and_restore(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    from wavetwin.domain import AudioMetadata

    monkeypatch.setattr(
        "wavetwin.library.probe_file",
        lambda path: AudioMetadata(
            filename=Path(path).name,
            duration=10.0,
            bitrate=128_000,
            sample_rate=44_100,
            codec="mp3",
        ),
    )
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("a.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("c.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    b_id = ids["b.mp3"]
    c_id = ids["c.ogg"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")
    group = service.analysis().groups[0]
    assert service.analysis().pair_for(b_id, c_id).excluded is True
    plan = service.create_group_plan(group.id, ids["a.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    assert service.db.false_positive_pairs() == set()
    service.restore_batch(result.batch_id)
    pair = (min(b_id, c_id), max(b_id, c_id))
    assert pair in service.db.false_positive_pairs()
    records = service.list_false_positives()
    assert len(records) == 1
    assert (records[0].first.id, records[0].second.id) == pair
    assert service.analysis().pair_for(b_id, c_id).excluded is True


def test_archived_false_positive_with_active_endpoint_reactivates_and_drops(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("a.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("c.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    b_id = ids["b.mp3"]
    c_id = ids["c.ogg"]
    service.db.add_false_positives([(b_id, c_id)], "2026-01-01T00:00:00+00:00")

    def entry_for(batch_id: str) -> TrashEntry:
        track = service.db.get_track(b_id)
        assert track is not None
        return TrashEntry(
            batch_id=batch_id,
            original_track_id=b_id,
            original_path=track.path,
            relative_path="b.mp3",
            filename="b.mp3",
            size=track.size,
            mtime=track.mtime,
            duration=track.duration,
            fingerprint=track.fingerprint,
            bitrate=track.bitrate,
            sample_rate=track.sample_rate,
            codec=track.codec,
            title="",
            artist="",
            album="",
        )

    entry_one = entry_for("batch-one")
    service.db.record_trash_batch(
        TrashBatch(
            batch_id="batch-one",
            created_at="2026-01-01T00:00:01+00:00",
            state="quarantined",
            library_root=str(service.root),
            total_bytes=entry_one.size,
            keeper_summary="",
            restored_at=None,
            entries=(entry_one,),
        )
    )
    # The active endpoint c.ogg remains in the library while b.mp3 is archived.
    assert service.db.false_positive_pairs() == set()
    service.db.mark_batch_restored("batch-one", (entry_one,), "2026-01-02T00:00:00+00:00")
    pair = (min(b_id, c_id), max(b_id, c_id))
    assert pair in service.db.false_positive_pairs()

    entry_two = entry_for("batch-two")
    service.db.record_trash_batch(
        TrashBatch(
            batch_id="batch-two",
            created_at="2026-01-03T00:00:00+00:00",
            state="quarantined",
            library_root=str(service.root),
            total_bytes=entry_two.size,
            keeper_summary="",
            restored_at=None,
            entries=(entry_two,),
        )
    )
    c_path = service.root / "c.ogg"
    info = os.lstat(c_path)
    discovered = []
    for path in service.db.all_tracks():
        if path.filename == "c.ogg":
            discovered.append(
                DiscoveredFile(
                    path=str(c_path),
                    filename="c.ogg",
                    size=info.st_size + 1,
                    mtime=info.st_mtime,
                )
            )
        else:
            path_info = os.lstat(path.path)
            discovered.append(
                DiscoveredFile(
                    path=path.path,
                    filename=path.filename,
                    size=path_info.st_size,
                    mtime=path_info.st_mtime,
                )
            )
    service.db.sync_discovered(discovered)
    service.db.mark_batch_restored("batch-two", (entry_two,), "2026-01-04T00:00:00+00:00")
    assert service.db.false_positive_pairs() == set()


# Finding 7 -----------------------------------------------------------------


def test_confirm_captures_fresh_fingerprint_and_metadata_for_restore(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    base_fp = (100, 101, 102, 103, 104, 105, 106, 107, 108, 109)
    fresh_fp = (100, 101, 102, 103, 104, 105, 106, 107, 108, 199)
    _manager, service, ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", base_fp, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", base_fp, bitrate=128_000, sample_rate=44_100),
        ],
    )
    copy_path = service.root / "copy2.ogg"
    info = os.lstat(copy_path)
    copy_path.write_bytes(fingerprint_csv(fresh_fp))
    os.utime(copy_path, ns=(info.st_atime_ns, info.st_mtime_ns))
    assert os.lstat(copy_path).st_size == info.st_size

    from wavetwin.domain import AudioMetadata

    def fresh_probe(path: str | Path) -> AudioMetadata:
        return AudioMetadata(
            filename=Path(path).name,
            duration=42.0,
            bitrate=192_000,
            sample_rate=48_000,
            codec="mp3",
            title="Fresh Title",
            artist="Fresh Artist",
            album="Fresh Album",
        )

    monkeypatch.setattr("wavetwin.library.probe_file", fresh_probe)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    service.restore_batch(result.batch_id)
    restored = next(track for track in service.db.all_tracks() if track.filename == "copy2.ogg")
    assert restored.fingerprint == fresh_fp
    assert restored.fingerprint != base_fp
    assert restored.duration == 42.0
    assert restored.bitrate == 192_000
    assert restored.sample_rate == 48_000
    assert restored.codec == "mp3"
    assert (restored.title, restored.artist, restored.album) == (
        "Fresh Title",
        "Fresh Artist",
        "Fresh Album",
    )
    assert restored.size == os.lstat(copy_path).st_size
    assert restored.mtime == os.lstat(copy_path).st_mtime
    assert restored.processed is True


def test_legacy_restore_entry_without_fingerprint_is_marked_unprocessed(
    tmp_path: Path, fake_fpcalc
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
    result = service.confirm_plan(plan.token, plan.phrase)
    connection = sqlite3.connect(service.db.path)
    connection.execute(
        "UPDATE trash_entries SET fingerprint = '' WHERE batch_id = ?",
        (result.batch_id,),
    )
    connection.commit()
    connection.close()
    service.restore_batch(result.batch_id)
    restored = next(track for track in service.db.all_tracks() if track.filename == "copy2.ogg")
    assert restored.processed is False
    assert restored.fingerprint == ()


# Finding 8 -----------------------------------------------------------------


def test_bulk_eligibility_is_snapshot_aware_and_shared_with_planner(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, _ids = make_library(
        tmp_path,
        [
            SeedSpec("a1.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("a2.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("b1.flac", OTHER_FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b2.mp3", OTHER_FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    (service.root / "b2.mp3").unlink()
    eligibility = service.bulk_eligibility()
    assert eligibility.eligible_group_count == 1
    assert eligibility.removal_count == 1
    assert len(eligibility.skipped) == 1
    assert "b2.mp3" in (eligibility.skipped[0].reason or "")
    assert eligibility.skipped[0].keeper.filename == "b1.flac"
    plan = service.create_bulk_plan()
    assert len(plan.groups) == 1
    assert plan.removal_count == 1
    assert plan.phrase == "remove 1 file"
    assert plan.groups[0].keeper_filename == "a1.flac"

    (service.root / "a2.mp3").unlink()
    assert service.bulk_eligibility().eligible_group_count == 0
    with pytest.raises(NoEligibleGroupsError):
        service.create_bulk_plan()


def test_bulk_plan_tokens_are_reused_and_prior_plans_invalidated(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, _ids = make_library(
        tmp_path,
        [
            SeedSpec("a1.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("a2.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("b1.flac", OTHER_FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b2.mp3", OTHER_FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    first = service.get_or_create_bulk_plan()
    second = service.get_or_create_bulk_plan()
    assert first.token == second.token
    assert len([plan for plan in service._plans.values() if plan.bulk]) == 1
    third = service.create_bulk_plan()
    assert third.token != first.token
    assert len([plan for plan in service._plans.values() if plan.bulk]) == 1
    with pytest.raises(PlanUnavailableError):
        service.get_active_plan(first.token)


# Finding 9 -----------------------------------------------------------------


def test_failed_scan_invalidates_and_refreshes_analysis_cache(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    manager, service, _ids = make_library(
        tmp_path,
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    assert len(service.analysis().groups) == 1

    def partial_failure(db, root, progress=None, **kwargs):
        kept = []
        for track in db.all_tracks():
            if track.filename == "copy2.ogg":
                continue
            info = os.lstat(track.path)
            kept.append(DiscoveredFile(track.path, track.filename, info.st_size, info.st_mtime))
        db.sync_discovered(kept)
        raise RuntimeError("simulated partial scan failure")

    monkeypatch.setattr("wavetwin.library.run_scan", partial_failure)
    service.start_scan()
    service.wait_for_scan(10.0)
    progress = service.scan_progress()
    assert progress.phase == "failed"
    assert "simulated partial scan failure" in progress.message
    assert service.analysis().groups == ()
    entries = {entry.id: entry for entry in manager.list_libraries()}
    assert entries[service.library_id].track_count == 1
    assert entries[service.library_id].group_count == 0


def test_post_commit_analysis_errors_do_not_fail_committed_confirm_or_restore(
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
    real_analyze = analyze_database
    calls = {"count": 0}

    def fail_after_commit(db):
        calls["count"] += 1
        if calls["count"] >= 2:
            raise DatabaseError("simulated post-commit analysis failure")
        return real_analyze(db)

    monkeypatch.setattr("wavetwin.library.analyze_database", fail_after_commit)
    result = service.confirm_plan(plan.token, plan.phrase)
    assert result.moved_count == 1
    assert (service.root / "copy2.ogg").exists() is False
    assert service.list_trash_batches()[0].batch_id == result.batch_id

    monkeypatch.setattr(
        "wavetwin.library.analyze_database",
        lambda _db: (_ for _ in ()).throw(DatabaseError("simulated restore analysis failure")),
    )
    restore_result = service.restore_batch(result.batch_id)
    assert restore_result.restored_count == 1
    assert (service.root / "copy2.ogg").exists()
    assert service.list_trash_batches()[0].state == "restored"


# Finding 14 ----------------------------------------------------------------


def test_malformed_registry_entries_are_coerced_or_skipped(tmp_path: Path) -> None:
    data_dir = tmp_path / "data"
    data_dir.mkdir()
    music = tmp_path / "music"
    music.mkdir()
    registry = {
        "version": 1,
        "libraries": {
            "coerced": {
                "root": str(music),
                "created_at": 123,
                "last_opened_at": None,
                "last_scan_at": 456,
                "track_count": "not-a-number",
                "group_count": None,
            },
            "numeric": {
                "root": str(music),
                "track_count": "42",
                "group_count": 3,
            },
            "bad-root": {"root": 123},
            "missing-root": {},
        },
    }
    (data_dir / "libraries.json").write_text(json.dumps(registry))
    manager = LibraryManager(data_dir)
    entries = {entry.id: entry for entry in manager.list_libraries()}
    assert set(entries) == {"coerced", "numeric"}
    assert entries["coerced"].track_count == 0
    assert entries["coerced"].group_count == 0
    assert entries["coerced"].last_scan_at is None
    assert entries["coerced"].created_at == ""
    assert entries["numeric"].track_count == 42
    assert entries["numeric"].group_count == 3
    with pytest.raises(LibraryError):
        manager.get_library("bad-root")
    (data_dir / "libraries.json").write_text("{not valid json")
    with pytest.raises(LibraryError):
        manager.list_libraries()


def test_database_initialize_wraps_os_errors(tmp_path: Path) -> None:
    directory_path = tmp_path / "not-a-db"
    directory_path.mkdir()
    database = Database(directory_path)
    with pytest.raises(DatabaseError):
        database.initialize()


# Finding 18 ----------------------------------------------------------------


def test_forget_library_rejects_active_scan_and_forgotten_service_cannot_scan(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    manager, service, _ids = make_library(tmp_path)
    entered = threading.Event()
    release = threading.Event()

    def blocking_scan(db, root, progress=None, **kwargs):
        entered.set()
        release.wait(5.0)
        return ScanOutcome(
            discovered=0,
            added=0,
            changed=0,
            pruned=0,
            processed=0,
            failed=0,
            groups=0,
            discovery_errors=(),
            analysis=analyze_database(db),
        )

    monkeypatch.setattr("wavetwin.library.run_scan", blocking_scan)
    service.start_scan()
    assert entered.wait(5.0)
    try:
        with pytest.raises(ScanInProgressError):
            manager.forget_library(service.library_id)
        assert manager.get_library(service.library_id) is service
        assert any(entry.id == service.library_id for entry in manager.list_libraries())
    finally:
        release.set()
        service.wait_for_scan(10.0)
    assert manager.forget_library(service.library_id) is True
    assert manager.get_library(service.library_id) is None
    with pytest.raises(LibraryError):
        service.start_scan()


def test_forget_library_and_start_scan_do_not_orphan_a_scanning_service(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    def run_attempt(
        manager: LibraryManager,
        service: Any,
        barrier: threading.Barrier,
        outcome: dict[str, str],
        action: str,
    ) -> None:
        barrier.wait()
        try:
            if action == "scan":
                service.start_scan()
                outcome["scan"] = "started"
            else:
                manager.forget_library(service.library_id)
                outcome["forget"] = "forgot"
        except WaveTwinError as exc:
            outcome[action] = type(exc).__name__

    for iteration in range(8):
        iteration_dir = tmp_path / f"iteration-{iteration}"
        manager, service, _ids = make_library(iteration_dir)
        release = threading.Event()

        def blocking_scan(db, root, progress=None, release_event=release, **kwargs):
            release_event.wait(3.0)
            return ScanOutcome(
                discovered=0,
                added=0,
                changed=0,
                pruned=0,
                processed=0,
                failed=0,
                groups=0,
                discovery_errors=(),
                analysis=analyze_database(db),
            )

        monkeypatch.setattr("wavetwin.library.run_scan", blocking_scan)
        barrier = threading.Barrier(2)
        outcome: dict[str, str] = {}
        scan_thread = threading.Thread(
            target=run_attempt, args=(manager, service, barrier, outcome, "scan")
        )
        forget_thread = threading.Thread(
            target=run_attempt, args=(manager, service, barrier, outcome, "forget")
        )
        scan_thread.start()
        forget_thread.start()
        scan_thread.join(5.0)
        forget_thread.join(5.0)
        release.set()
        if service.is_scanning():
            service.wait_for_scan(5.0)
        if outcome.get("forget") == "forgot":
            assert manager.get_library(service.library_id) is None
            assert service.is_scanning() is False
            assert outcome.get("scan") != "started"
        else:
            assert outcome.get("forget") == "ScanInProgressError"
            assert manager.get_library(service.library_id) is service
            assert outcome.get("scan") == "started"


# Finding 19 ----------------------------------------------------------------


def test_report_pluralizes_duplicate_group_counts(tmp_path: Path) -> None:
    from tests.test_report_cli import _tracks
    from wavetwin.report import render_report
    from wavetwin.scanner import analyze_tracks

    empty = render_report(analyze_tracks([]))
    assert "Found 0 duplicate groups." in empty
    one = render_report(analyze_tracks(_tracks()))
    assert "Found 1 duplicate group." in one
    assert "Found 1 duplicate groups." not in one
    tracks = _tracks()
    more = render_report(
        analyze_tracks(
            [
                *tracks,
                type(tracks[0])(
                    id=3,
                    path="/music/c.flac",
                    filename="c.flac",
                    size=100,
                    mtime=1.0,
                    duration=30.0,
                    fingerprint=(90, 91, 92),
                    bitrate=320000,
                    sample_rate=96000,
                    codec="flac",
                    title="",
                    artist="",
                    album="",
                    processed=True,
                    error=None,
                ),
                type(tracks[0])(
                    id=4,
                    path="/music/d.mp3",
                    filename="d.mp3",
                    size=100,
                    mtime=1.0,
                    duration=30.1,
                    fingerprint=(90, 91, 92),
                    bitrate=128000,
                    sample_rate=44100,
                    codec="mp3",
                    title="",
                    artist="",
                    album="",
                    processed=True,
                    error=None,
                ),
            ]
        )
    )
    assert "Found 2 duplicate groups." in more
