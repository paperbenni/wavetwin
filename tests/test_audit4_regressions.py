"""Regression tests for fourth-pass audit hardening items."""

from __future__ import annotations

import json
import sqlite3
from pathlib import Path
from typing import Any

import pytest

from tests.helpers import SeedSpec, seed_library
from wavetwin.database import Database
from wavetwin.domain import DatabaseError
from wavetwin.library import LibraryManager, LibraryService

FP = (1, 2, 3, 4, 5)
OTHER_FP = (21, 22, 23, 24, 25, 26)


def make_library(
    tmp_path: Path,
    specs: list[SeedSpec] | None = None,
) -> tuple[LibraryManager, LibraryService, dict[str, int]]:
    manager = LibraryManager(tmp_path / "data")
    if specs is None:
        specs = [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ]
    service, ids = seed_library(manager, tmp_path / "music", specs)
    return manager, service, ids


def test_scan_aborts_when_manifest_deleted_and_quarantine_db_read_fails(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path)
    root = service.root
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
    batch_dir = next(trash_dir.iterdir())
    manifest_path = batch_dir / "manifest.json"
    manifest_text = manifest_path.read_text()
    assert json.loads(manifest_text)["state"] == "pending_quarantine"
    copy_bytes = (batch_dir / "copy2.ogg").read_bytes()
    nested_bytes = (batch_dir / "low" / "copy1.mp3").read_bytes()
    assert len(service.db.all_tracks()) == 3

    manifest_path.unlink()
    service.start_scan()
    service.wait_for_scan(10.0)
    progress = service.scan_progress()
    assert progress.phase == "failed"
    assert "quarantine" in progress.message.lower()
    assert "pending" in progress.message.lower()
    warnings = service.reconcile_warnings()
    assert any("Could not inspect database for quarantine" in warning for warning in warnings)
    assert any("no readable manifest" in warning for warning in warnings)
    assert service.last_scan_outcome() is None
    assert len(service.db.all_tracks()) == 3
    assert not (root / "copy2.ogg").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    assert (batch_dir / "copy2.ogg").read_bytes() == copy_bytes
    assert (batch_dir / "low" / "copy1.mp3").read_bytes() == nested_bytes

    manifest_path.write_text(manifest_text)
    monkeypatch.setattr(service.db, "record_trash_batch", original_record)
    monkeypatch.setattr(service.db, "get_trash_batch", original_get)
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    assert reloaded.reconcile_warnings() == ()
    assert len(reloaded.db.all_tracks()) == 3
    assert (root / "copy2.ogg").exists()
    assert (root / "low" / "copy1.mp3").exists()
    assert not batch_dir.exists()
    reloaded.start_scan()
    reloaded.wait_for_scan(10.0)
    assert reloaded.scan_progress().phase == "done"


def test_clean_quarantined_and_restored_batches_allow_scanning(tmp_path: Path, fake_fpcalc) -> None:
    specs = [
        SeedSpec("keep-a.flac", FP, bitrate=320_000, sample_rate=96_000),
        SeedSpec("copy-a.mp3", FP, bitrate=128_000, sample_rate=44_100),
        SeedSpec("keep-b.flac", OTHER_FP, bitrate=320_000, sample_rate=96_000),
        SeedSpec("copy-b.mp3", OTHER_FP, bitrate=128_000, sample_rate=44_100),
    ]
    _manager, service, ids = make_library(tmp_path, specs)
    groups = service.analysis().groups
    group_a = next(group for group in groups if ids["keep-a.flac"] in group.member_ids)
    plan_a = service.create_group_plan(group_a.id, ids["keep-a.flac"])
    result_a = service.confirm_plan(plan_a.token, plan_a.phrase)
    group_b = next(group for group in groups if ids["keep-b.flac"] in group.member_ids)
    plan_b = service.create_group_plan(group_b.id, ids["keep-b.flac"])
    result_b = service.confirm_plan(plan_b.token, plan_b.phrase)
    service.restore_batch(result_b.batch_id)

    trash_dir = service.root / ".wavetwin" / "trash"
    empty_batch = trash_dir / "20261222T000000Z-empty001"
    empty_batch.mkdir()
    states = {(batch.batch_id, batch.state) for batch in service.list_trash_batches()}
    assert (result_a.batch_id, "quarantined") in states
    assert (result_b.batch_id, "restored") in states

    service.start_scan()
    service.wait_for_scan(10.0)
    progress = service.scan_progress()
    assert progress.phase == "done", progress.message
    assert service.reconcile_warnings() == ()
    assert service.last_scan_outcome() is not None
    assert not empty_batch.exists()
    assert len(service.db.all_tracks()) == 3


@pytest.mark.parametrize("method_name", ["all_tracks", "get_trash_batch"])
def test_reconcile_handles_raw_sqlite_errors_on_init_and_scan(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch, method_name: str
) -> None:
    _manager, service, ids = make_library(tmp_path)
    root = service.root
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, ids["keeper.flac"])
    result = service.confirm_plan(plan.token, plan.phrase)
    batch_dir = root / ".wavetwin" / "trash" / result.batch_id
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()
    original_all_tracks = Database.all_tracks
    paths_before = [track.path for track in original_all_tracks(service.db)]

    def failing_read(db: Database, *args: Any, **kwargs: Any) -> Any:
        raise sqlite3.OperationalError("disk I/O error")

    monkeypatch.setattr(Database, method_name, failing_read)
    reloaded_manager = LibraryManager(tmp_path / "data")
    reloaded = reloaded_manager.get_library(service.library_id)
    assert reloaded is not None
    init_warnings = reloaded.reconcile_warnings()
    assert any("disk I/O error" in warning for warning in init_warnings)
    assert [track.path for track in original_all_tracks(reloaded.db)] == paths_before

    reloaded.start_scan()
    reloaded.wait_for_scan(10.0)
    progress = reloaded.scan_progress()
    assert progress.phase == "failed"
    assert "quarantine" in progress.message.lower()
    assert "pending" in progress.message.lower()
    scan_warnings = reloaded.reconcile_warnings()
    assert any("disk I/O error" in warning for warning in scan_warnings)
    assert reloaded.last_scan_outcome() is None
    assert [track.path for track in original_all_tracks(reloaded.db)] == paths_before
    assert not (root / "copy2.ogg").exists()
    assert not (root / "low" / "copy1.mp3").exists()
    assert (batch_dir / "copy2.ogg").exists()
    assert (batch_dir / "low" / "copy1.mp3").exists()


@pytest.mark.parametrize(
    ("method_name", "args", "expected"),
    [
        ("all_tracks", (), "Could not read tracks"),
        ("get_trash_batch", ("batch-1",), "Could not read quarantine batch"),
        ("list_trash_batches", (), "Could not list quarantine batches"),
    ],
)
def test_database_read_methods_wrap_sqlite_errors(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    method_name: str,
    args: tuple[Any, ...],
    expected: str,
) -> None:
    database = Database(tmp_path / "library.db")
    database.initialize()

    def failing_connection() -> Any:
        raise sqlite3.OperationalError("disk I/O error")

    monkeypatch.setattr(database, "_connection", failing_connection)
    with pytest.raises(DatabaseError) as error:
        getattr(database, method_name)(*args)
    assert expected in str(error.value)
    assert "disk I/O error" in str(error.value)
