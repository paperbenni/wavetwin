"""Service tests for false positives, removal plans, confirmation and rollback."""

from __future__ import annotations

import json
import os
import threading
from pathlib import Path

import pytest

from tests.helpers import SeedSpec, seed_library
from wavetwin.domain import (
    ConfirmRejectedError,
    DatabaseError,
    GroupNotFoundError,
    NoEligibleGroupsError,
    PlanUnavailableError,
    RemovalNotAllowedError,
    ScanInProgressError,
    TrashError,
)
from wavetwin.library import LibraryManager, LibraryService
from wavetwin.trash import new_batch_name

FP = (1, 2, 3, 4, 5)


def make_library(tmp_path: Path, fake_fpcalc: object, *, clock=None, ttl: float = 900.0):
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000, title="Keep Me"),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    if clock is not None:
        service = LibraryService(
            service.library_id,
            service.root,
            service.db,
            manager=manager,
            clock=clock,
            plan_ttl_seconds=ttl,
        )
    return manager, service, ids


def original_files(service: LibraryService, ids: dict[str, int]) -> dict[str, bytes]:
    result = {}
    for track in service.db.all_tracks():
        result[track.path] = Path(track.path).read_bytes()
    return result


def test_group_plan_confirm_quarantines_copies_and_writes_manifest(
    tmp_path: Path, fake_fpcalc
) -> None:
    manager, service, ids = make_library(tmp_path, fake_fpcalc)
    analysis = service.analysis()
    assert len(analysis.groups) == 1
    group = analysis.groups[0]
    assert group.recommended_keeper_id == ids["keeper.flac"]
    keeper_id = ids["keeper.flac"]
    plan = service.create_group_plan(group.id, keeper_id)
    assert plan.removal_count == 2
    assert plan.phrase == "remove 2 files"
    assert plan.token not in {"", keeper_id}
    assert service.get_active_plan(plan.token).token == plan.token
    assert {snapshot.track_id for snapshot in plan.groups[0].removals} == {
        ids["low/copy1.mp3"],
        ids["copy2.ogg"],
    }
    result = service.confirm_plan(plan.token, plan.phrase)
    assert result.moved_count == 2
    assert result.total_bytes == sum(snapshot.size for snapshot in plan.groups[0].removals)
    root = service.root
    batch_dir = root / ".wavetwin" / "trash" / result.batch_id
    assert (batch_dir / "low" / "copy1.mp3").is_file()
    assert (batch_dir / "copy2.ogg").is_file()
    assert (root / "keeper.flac").is_file()
    assert not (root / "low" / "copy1.mp3").exists()
    assert not (root / "copy2.ogg").exists()
    manifest = json.loads((batch_dir / "manifest.json").read_text())
    assert manifest["batch_id"] == result.batch_id
    assert manifest["library_root"] == str(root)
    assert manifest["keepers"][0]["track_id"] == keeper_id
    relative_entries = sorted(entry["relative_path"] for entry in manifest["entries"])
    assert relative_entries == ["copy2.ogg", "low/copy1.mp3"]
    assert manifest["entries"][0]["fingerprint"] == list(FP)
    batches = service.list_trash_batches()
    assert len(batches) == 1
    assert batches[0].batch_id == result.batch_id
    assert batches[0].state == "quarantined"
    assert batches[0].total_bytes == result.total_bytes
    assert len(service.list_trash_batches()[0].entries) == 2
    assert service.db.get_track(keeper_id) is not None
    assert service.db.get_track(ids["low/copy1.mp3"]) is None
    assert service.analysis().groups == ()
    with pytest.raises(PlanUnavailableError):
        service.get_active_plan(plan.token)
    with pytest.raises(PlanUnavailableError):
        service.confirm_plan(plan.token, plan.phrase)
    # Registry summary updated.
    entries = {entry.id: entry for entry in manager.list_libraries()}
    assert entries[service.library_id].track_count == 1
    assert entries[service.library_id].group_count == 0


def test_single_removal_uses_singular_phrase(tmp_path: Path, fake_fpcalc) -> None:
    manager = LibraryManager(tmp_path / "data")
    service, _ids = seed_library(
        manager,
        tmp_path / "music",
        [SeedSpec("a.flac", FP), SeedSpec("b.mp3", FP, bitrate=128_000)],
    )
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    assert plan.removal_count == 1
    assert plan.phrase == "remove 1 file"
    with pytest.raises(ConfirmRejectedError):
        service.confirm_plan(plan.token, "remove 2 files")
    assert (service.root / "a.flac").exists()
    assert (service.root / "b.mp3").exists()


def test_plan_rejects_unknown_group_and_invalid_keeper(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    group = service.analysis().groups[0]
    with pytest.raises(GroupNotFoundError):
        service.create_group_plan("does-not-exist", ids["keeper.flac"])
    with pytest.raises(RemovalNotAllowedError):
        service.create_group_plan(group.id, 9999)
    service.mark_group_false_positive(group.id)
    with pytest.raises(GroupNotFoundError):
        service.create_group_plan(group.id, ids["keeper.flac"])


def test_transitive_group_requires_direct_keeper_and_allows_bridge(
    tmp_path: Path, fake_fpcalc
) -> None:
    base = (1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
    fingerprint_a = base
    fingerprint_b = (*base[:-1], 99)
    fingerprint_c = (88, *base[1:-1], 99)
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("a.mp3", fingerprint_a, bitrate=128_000, sample_rate=44_100),
            SeedSpec("b.flac", fingerprint_b, bitrate=320_000, sample_rate=96_000),
            SeedSpec("c.ogg", fingerprint_c, bitrate=128_000, sample_rate=44_100),
        ],
    )
    analysis = service.analysis()
    assert len(analysis.groups) == 1
    group = analysis.groups[0]
    assert group.recommended_keeper_id == ids["b.flac"]
    # A is a member but does not directly match C, so A cannot keep.
    with pytest.raises(RemovalNotAllowedError):
        service.create_group_plan(group.id, ids["a.mp3"])
    plan = service.create_group_plan(group.id, ids["b.flac"])
    assert {snapshot.track_id for snapshot in plan.groups[0].removals} == {
        ids["a.mp3"],
        ids["c.ogg"],
    }
    result = service.confirm_plan(plan.token, plan.phrase)
    assert result.moved_count == 2
    assert (service.root / "b.flac").exists()
    assert not (service.root / "a.mp3").exists()
    assert not (service.root / "c.ogg").exists()


def test_wrong_phrase_consumes_token_and_moves_nothing(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    with pytest.raises(ConfirmRejectedError, match="No files were moved"):
        service.confirm_plan(plan.token, "remove 1 file")
    with pytest.raises(PlanUnavailableError):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()
    assert len(service.analysis().groups) == 1


def test_unknown_and_expired_tokens(tmp_path: Path, fake_fpcalc) -> None:
    now = [100.0]
    _manager, service, ids = make_library(tmp_path, fake_fpcalc, clock=lambda: now[0])
    with pytest.raises(PlanUnavailableError):
        service.confirm_plan("missing-token", "remove 2 files")
    with pytest.raises(PlanUnavailableError):
        service.get_active_plan("missing-token")
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    assert plan.expires_at == 100.0 + 900.0
    now[0] = 1000.01
    with pytest.raises(PlanUnavailableError, match="expired"):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    plan2 = service.create_group_plan(group.id, group.recommended_keeper_id)
    now[0] += 900.0
    with pytest.raises(PlanUnavailableError, match="expired"):
        service.get_active_plan(plan2.token)
    assert original_files(service, ids) == before


def test_group_change_after_plan_is_rejected(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    service.mark_group_false_positive(group.id)
    with pytest.raises(ConfirmRejectedError, match="No files were moved"):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()
    with pytest.raises(GroupNotFoundError):
        service.mark_group_false_positive(group.id)


def test_excluded_pair_after_plan_is_rejected(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    keeper_id = group.recommended_keeper_id
    copy_id = ids["copy2.ogg"]
    plan = service.create_group_plan(group.id, keeper_id)
    service.db.add_false_positives([(keeper_id, copy_id)], "2026-12-22T00:00:00+00:00")
    with pytest.raises(ConfirmRejectedError, match="No files were moved"):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()


def test_modified_file_or_mtime_after_plan_is_rejected(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, _ids = make_library(tmp_path, fake_fpcalc)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    copy = service.root / "copy2.ogg"
    info = os.lstat(copy)
    os.utime(copy, ns=(info.st_atime_ns, info.st_mtime_ns + 5_000_000_000))
    with pytest.raises(ConfirmRejectedError, match="changed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert copy.exists() and (service.root / "low" / "copy1.mp3").exists()
    assert not (service.root / ".wavetwin").exists()
    # Size change as well, with a fresh plan.
    plan2 = service.create_group_plan(group.id, group.recommended_keeper_id)
    (service.root / "low" / "copy1.mp3").write_bytes(b"1,2,3,4,5-extra")
    with pytest.raises(ConfirmRejectedError, match="changed"):
        service.confirm_plan(plan2.token, plan2.phrase)
    assert not (service.root / ".wavetwin").exists()


def test_keeper_change_after_plan_is_rejected(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    keeper_path = service.root / "keeper.flac"
    info = os.lstat(keeper_path)
    os.utime(keeper_path, ns=(info.st_atime_ns, info.st_mtime_ns + 5_000_000_000))
    with pytest.raises(ConfirmRejectedError, match="keeper file changed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert keeper_path.read_bytes() == before[str(keeper_path)]
    assert (service.root / "copy2.ogg").exists()
    assert not (service.root / ".wavetwin").exists()


def test_fresh_fingerprint_change_with_same_size_and_mtime_is_rejected(
    tmp_path: Path, fake_fpcalc
) -> None:
    _manager, service, _ids = make_library(tmp_path, fake_fpcalc)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    copy = service.root / "copy2.ogg"
    info = os.lstat(copy)
    original = copy.read_bytes()
    replacement = b"9,8,7,6,5"
    assert len(replacement) == len(original)
    copy.write_bytes(replacement)
    os.utime(copy, ns=(info.st_atime_ns, info.st_mtime_ns))
    assert os.lstat(copy).st_size == info.st_size
    with pytest.raises(ConfirmRejectedError, match="Fresh fingerprint check failed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert copy.read_bytes() == replacement
    assert (service.root / "low" / "copy1.mp3").exists()
    assert not (service.root / ".wavetwin").exists()


def test_symlink_replacement_after_plan_is_rejected(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, _ids = make_library(tmp_path, fake_fpcalc)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    copy = service.root / "copy2.ogg"
    copy.unlink()
    copy.symlink_to(service.root / "keeper.flac")
    with pytest.raises(ConfirmRejectedError, match="No files were moved"):
        service.confirm_plan(plan.token, plan.phrase)
    assert (service.root / "keeper.flac").exists()
    assert (service.root / "low" / "copy1.mp3").exists()
    assert copy.is_symlink()
    assert not (service.root / ".wavetwin").exists()


def test_scan_in_progress_blocks_plans_confirm_and_restore(
    tmp_path: Path, fake_fpcalc, monkeypatch: pytest.MonkeyPatch
) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    entered = threading.Event()
    release = threading.Event()

    def blocking_scan(db, root, progress=None, **kwargs):
        entered.set()
        release.wait(5.0)
        raise RuntimeError("simulated scan stop")

    monkeypatch.setattr("wavetwin.library.run_scan", blocking_scan)
    service.start_scan()
    assert entered.wait(5.0)
    try:
        with pytest.raises(ScanInProgressError):
            service.start_scan()
        with pytest.raises(ScanInProgressError):
            service.create_group_plan(group.id, ids["keeper.flac"])
        with pytest.raises(ScanInProgressError):
            service.create_bulk_plan()
        with pytest.raises(ScanInProgressError):
            service.mark_group_false_positive(group.id)
        with pytest.raises(ScanInProgressError):
            service.unmark_false_positive(1, 2)
        with pytest.raises(ScanInProgressError):
            service.restore_batch("anything")
        with pytest.raises(ConfirmRejectedError, match="scan is running"):
            service.confirm_plan(plan.token, plan.phrase)
        with pytest.raises(PlanUnavailableError):
            service.confirm_plan(plan.token, plan.phrase)
    finally:
        release.set()
        service.wait_for_scan(10.0)
    assert service.scan_progress().phase == "failed"
    assert service.scan_progress().message
    assert (service.root / "keeper.flac").exists()
    assert (service.root / "copy2.ogg").exists()
    assert not (service.root / ".wavetwin").exists()


def test_move_failure_rolls_back_every_file(tmp_path: Path, fake_fpcalc, monkeypatch) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    original_move = __import__("wavetwin.trash", fromlist=["move_path"]).move_path
    calls = {"count": 0}

    def flaky_move(source: Path, destination: Path) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise OSError("simulated EXDEV")
        original_move(source, destination)

    monkeypatch.setattr("wavetwin.trash.move_path", flaky_move)
    with pytest.raises(TrashError, match=r"moved back|Quarantine failed"):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()
    assert service.list_trash_batches() == []
    assert len(service.analysis().groups) == 1


def test_database_failure_after_moves_rolls_back(tmp_path: Path, fake_fpcalc, monkeypatch) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)

    def failing_commit(batch) -> None:
        raise DatabaseError("simulated database write failure")

    monkeypatch.setattr(service.db, "record_trash_batch", failing_commit)
    with pytest.raises(TrashError, match="moved back"):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()
    assert service.list_trash_batches() == []


def test_reserved_batch_name_conflict_moves_nothing(
    tmp_path: Path, fake_fpcalc, monkeypatch
) -> None:
    _manager, service, ids = make_library(tmp_path, fake_fpcalc)
    before = original_files(service, ids)
    group = service.analysis().groups[0]
    plan = service.create_group_plan(group.id, group.recommended_keeper_id)
    fixed = "20261222T000000Z-deadbeef"
    monkeypatch.setattr("wavetwin.library.new_batch_name", lambda now=None: fixed)
    conflict = service.root / ".wavetwin" / "trash" / fixed
    conflict.mkdir(parents=True)
    with pytest.raises(TrashError):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (conflict / "copy2.ogg").exists()
    assert list((service.root / ".wavetwin" / "trash").iterdir()) == [conflict]


def test_bulk_plan_removes_all_eligible_groups_atomically(tmp_path: Path, fake_fpcalc) -> None:
    manager = LibraryManager(tmp_path / "data")
    other_fp = (10, 11, 12, 13, 14)
    service, _ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("a1.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("a2.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("b1.flac", other_fp, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b2.mp3", other_fp, bitrate=128_000, sample_rate=44_100),
            SeedSpec("lone.flac", (20, 21, 22, 23, 24), bitrate=320_000, sample_rate=96_000),
        ],
    )
    analysis = service.analysis()
    assert len(analysis.groups) == 2
    plan = service.create_bulk_plan()
    assert plan.bulk is True
    assert plan.removal_count == 2
    assert plan.phrase == "remove 2 files"
    assert len(plan.groups) == 2
    result = service.confirm_plan(plan.token, plan.phrase)
    assert result.moved_count == 2
    remaining = sorted(track.filename for track in service.db.all_tracks())
    assert remaining == ["a1.flac", "b1.flac", "lone.flac"]
    assert service.analysis().groups == ()
    assert (service.root / "a1.flac").exists()
    assert (service.root / "b1.flac").exists()


def test_bulk_plan_skips_ineligible_and_reports_none(tmp_path: Path, fake_fpcalc) -> None:
    base = (1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
    manager = LibraryManager(tmp_path / "data")
    # Recommended keeper is A (highest score) but A does not directly match C.
    service, _ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("a.flac", base, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b.mp3", (*base[:-1], 99), bitrate=128_000, sample_rate=44_100),
            SeedSpec(
                "c.ogg",
                (88, *base[1:-1], 99),
                bitrate=128_000,
                sample_rate=44_100,
            ),
        ],
    )
    assert len(service.analysis().groups) == 1
    with pytest.raises(NoEligibleGroupsError):
        service.create_bulk_plan()
    # No files or quarantine folders were created by planning.
    assert not (service.root / ".wavetwin").exists()
    # Mark the group as false positive: still no eligible groups.
    service.mark_group_false_positive(service.analysis().groups[0].id)
    with pytest.raises(NoEligibleGroupsError):
        service.create_bulk_plan()


def test_bulk_confirm_rejected_if_one_group_changes(tmp_path: Path, fake_fpcalc) -> None:
    manager = LibraryManager(tmp_path / "data")
    other_fp = (10, 11, 12, 13, 14)
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("a1.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("a2.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("b1.flac", other_fp, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b2.mp3", other_fp, bitrate=128_000, sample_rate=44_100),
        ],
    )
    before = original_files(service, ids)
    plan = service.create_bulk_plan()
    group_b = next(
        group for group in service.analysis().groups if ids["b1.flac"] in group.member_ids
    )
    service.mark_group_false_positive(group_b.id)
    with pytest.raises(ConfirmRejectedError):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()


def test_bulk_move_failure_rolls_back_across_groups(
    tmp_path: Path, fake_fpcalc, monkeypatch
) -> None:
    manager = LibraryManager(tmp_path / "data")
    other_fp = (10, 11, 12, 13, 14)
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("a1.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("a2.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("b1.flac", other_fp, bitrate=320_000, sample_rate=96_000),
            SeedSpec("b2.mp3", other_fp, bitrate=128_000, sample_rate=44_100),
        ],
    )
    before = original_files(service, ids)
    plan = service.create_bulk_plan()
    original_move = __import__("wavetwin.trash", fromlist=["move_path"]).move_path
    calls = {"count": 0}

    def flaky_move(source: Path, destination: Path) -> None:
        calls["count"] += 1
        if calls["count"] == 2:
            raise OSError("simulated device error")
        original_move(source, destination)

    monkeypatch.setattr("wavetwin.trash.move_path", flaky_move)
    with pytest.raises(TrashError):
        service.confirm_plan(plan.token, plan.phrase)
    assert original_files(service, ids) == before
    assert not (service.root / ".wavetwin").exists()
    assert service.list_trash_batches() == []
    assert len(service.analysis().groups) == 2


def test_false_positive_mark_list_and_unmark(tmp_path: Path, fake_fpcalc) -> None:
    _manager, service, _ids = make_library(tmp_path, fake_fpcalc)
    group = service.analysis().groups[0]
    inserted = service.mark_group_false_positive(group.id)
    assert inserted == 3
    assert service.analysis().groups == ()
    pairs = service.list_false_positives()
    assert len(pairs) == 3
    assert all(pair.similarity == 1.0 for pair in pairs)
    assert all(pair.duration_diff == 0.0 for pair in pairs)
    assert all(pair.created_at.endswith("+00:00") for pair in pairs)
    first = pairs[0]
    assert service.unmark_false_positive(first.first.id, first.second.id) is True
    assert service.unmark_false_positive(first.first.id, first.second.id) is False
    assert len(service.list_false_positives()) == 2
    # The unmarked pair reconnects only those two tracks.
    remaining_groups = service.analysis().groups
    assert len(remaining_groups) == 1
    assert remaining_groups[0].member_ids == (
        min(first.first.id, first.second.id),
        max(first.first.id, first.second.id),
    )
    for pair in list(service.list_false_positives()):
        assert service.unmark_false_positive(pair.second.id, pair.first.id) is True
    assert service.list_false_positives() == []
    assert len(service.analysis().groups) == 1
    assert len(service.analysis().groups[0].tracks) == 3


def test_forget_library_only_removes_registry_entry(tmp_path: Path, fake_fpcalc) -> None:
    manager, service, _ids = make_library(tmp_path, fake_fpcalc)
    assert manager.forget_library(service.library_id) is True
    assert manager.list_libraries() == []
    assert manager.get_library(service.library_id) is None
    assert (service.root / "keeper.flac").exists()
    assert (tmp_path / "data" / "libraries" / f"{service.library_id}.db").exists()
    assert manager.forget_library(service.library_id) is False
    reopened, is_new = manager.open_library(service.root)
    assert is_new is True
    assert reopened.library_id == service.library_id
    assert reopened.track_count() == 3


def test_unique_batch_names() -> None:
    names = {new_batch_name() for _ in range(20)}
    assert len(names) == 20
    assert all(len(name.split("-")[1]) == 8 for name in names)
