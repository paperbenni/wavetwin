"""Interactive UI flow tests using the NiceGUI User simulation plugin."""

from __future__ import annotations

import asyncio
import importlib
import os
import threading
import time
from pathlib import Path
from typing import Any

import pytest
from nicegui import ui

from tests.helpers import SeedSpec, fingerprint_csv, seed_library
from wavetwin.domain import DiscoveredFile, make_library_id
from wavetwin.library import LibraryManager, LibraryService
from wavetwin.scanner import ScanOutcome, ScanProgress, analyze_database

FP = (1, 2, 3, 4, 5)


def fake_fpcalc(path: str | Path) -> tuple[tuple[int, ...], float]:
    text = Path(path).read_text(encoding="utf-8")
    return tuple(int(part.strip()) for part in text.split(",") if part.strip()), 10.0


def patch_fingerprint(monkeypatch: pytest.MonkeyPatch) -> None:
    """Patch the library module object directly across NiceGUI module resets."""
    library_module = importlib.import_module("wavetwin.library")
    monkeypatch.setattr(library_module, "fingerprint_file", fake_fpcalc)


@pytest.fixture(autouse=True)
def ui_scenario(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> dict[str, Any]:
    """Seed a library and tell the NiceGUI main file where its data lives."""
    monkeypatch.setenv("WAVETWIN_TEST_WORKDIR", str(tmp_path))
    patch_fingerprint(monkeypatch)
    manager = LibraryManager(tmp_path / "data")
    service, ids = seed_library(
        manager,
        tmp_path / "music",
        [
            SeedSpec("keeper.flac", FP, bitrate=320_000, sample_rate=96_000),
            SeedSpec("low/copy1.mp3", FP, bitrate=128_000, sample_rate=44_100),
            SeedSpec("copy2.ogg", FP, bitrate=128_000, sample_rate=44_100),
        ],
    )
    group = service.analysis().groups[0]
    return {
        "service": service,
        "ids": ids,
        "library_id": service.library_id,
        "group_id": group.id,
    }


async def test_ui_full_group_removal_and_restore_flow(
    user: Any, ui_scenario: dict[str, Any], monkeypatch: pytest.MonkeyPatch
) -> None:
    service = ui_scenario["service"]
    library_id = ui_scenario["library_id"]
    patch_fingerprint(monkeypatch)
    await user.open(f"/libraries/{library_id}")
    await user.should_see("Audio files")
    await user.should_see("Recommended keeper")
    user.find("Compare & listen").click()
    await user.should_see("Which copy do you want to keep?")
    await user.should_see("Why these files are grouped")
    assert len(user.find(ui.audio).elements) == 3
    user.find("Review removal of other copies").click()
    await user.should_see("Total to move:")
    await user.should_see("remove 2 files")
    phrase_input = user.find(ui.input)
    assert len(phrase_input.elements) == 1
    phrase_input.type("remove 2 files")
    user.find("Move 2 files to quarantine").click()
    await user.should_see("Moved 2 files to quarantine.")
    await user.should_see("Open Recently removed")
    assert len(service.db.all_tracks()) == 1
    user.find("Recently removed").click()
    await user.should_see("Restore 2 files")
    await user.should_see("In quarantine")
    user.find("Restore 2 files").click()
    await user.should_see("Restored 2 files to the original locations.")
    assert len(service.db.all_tracks()) == 3
    assert (service.root / "low" / "copy1.mp3").exists()
    assert (service.root / "copy2.ogg").exists()


async def test_ui_false_positive_mark_and_unmark_flow(
    user: Any, ui_scenario: dict[str, Any]
) -> None:
    library_id = ui_scenario["library_id"]
    group_id = ui_scenario["group_id"]
    await user.open(f"/libraries/{library_id}/groups/{group_id}")
    await user.should_see("Mark as false positive")
    user.find("Mark as false positive").click()
    await user.should_see("Marked as false positive.")
    await user.should_see("No duplicate groups were found.")
    user.find("False positives").click()
    await user.should_see("Detect as duplicates again")
    await user.should_see("keeper.flac")
    for _ in range(3):
        buttons = user.find("Detect as duplicates again")
        assert buttons.elements
        buttons.click()
        await asyncio.sleep(0.15)
    await user.should_see("No false positives are marked.")
    user.find("Back to library").click()
    await user.should_see("Compare & listen")


async def test_ui_wrong_phrase_consumes_review_and_moves_nothing(
    user: Any, ui_scenario: dict[str, Any]
) -> None:
    service = ui_scenario["service"]
    library_id = ui_scenario["library_id"]
    group_id = ui_scenario["group_id"]
    await user.open(f"/libraries/{library_id}/groups/{group_id}")
    await user.should_see("Review removal of other copies")
    user.find("Review removal of other copies").click()
    await user.should_see("remove 2 files")
    user.find(ui.input).type("wrong phrase")
    user.find("Move 2 files to quarantine").click()
    await user.should_see("Could not remove files")
    await user.should_see("No files were moved")
    assert len(service.db.all_tracks()) == 3
    assert (service.root / "copy2.ogg").exists()
    assert not (service.root / ".wavetwin").exists()


async def test_ui_slow_confirm_does_not_block_healthz_or_event_loop(
    user: Any, ui_scenario: dict[str, Any], monkeypatch: pytest.MonkeyPatch
) -> None:
    library_id = ui_scenario["library_id"]
    group_id = ui_scenario["group_id"]
    await user.open(f"/libraries/{library_id}/groups/{group_id}")
    await user.should_see("Review removal of other copies")
    user.find("Review removal of other copies").click()
    await user.should_see("remove 2 files")
    started = threading.Event()
    release = threading.Event()
    calls = {"count": 0}
    original_confirm = LibraryService.confirm_plan

    def slow_confirm(self, token: str, phrase: str):
        calls["count"] += 1
        started.set()
        if not release.wait(5.0):
            raise RuntimeError("timed out waiting for release")
        return original_confirm(self, token, phrase)

    monkeypatch.setattr(LibraryService, "confirm_plan", slow_confirm)
    user.find(ui.input).type("remove 2 files")
    user.find("Move 2 files to quarantine").click()
    try:
        assert await asyncio.to_thread(started.wait, 3.0)
        ticks = {"count": 0}

        async def ticker() -> None:
            for _ in range(5):
                await asyncio.sleep(0.02)
                ticks["count"] += 1

        ticker_task = asyncio.create_task(ticker())
        health = await asyncio.wait_for(user.http_client.get("/healthz"), timeout=1.0)
        await asyncio.wait_for(ticker_task, timeout=1.0)
        assert health.status_code == 200
        assert health.json() == {"status": "ok"}
        assert ticks["count"] == 5
        buttons = user.find("Move 2 files to quarantine").elements
        assert buttons
        assert any(not getattr(button, "enabled", True) for button in buttons)
    finally:
        release.set()
    await user.should_see("Moved 2 files to quarantine.", retries=50)
    assert calls["count"] == 1


async def test_ui_scan_progress_updates_in_place_and_timer_stops(
    user: Any, ui_scenario: dict[str, Any], monkeypatch: pytest.MonkeyPatch
) -> None:
    library_module = importlib.import_module("wavetwin.library")
    started = threading.Event()
    stage_one = threading.Event()
    finish = threading.Event()

    def fake_run_scan(db, root, progress=None, **kwargs):
        started.set()
        if progress is not None:
            progress(ScanProgress(phase="discovering", updated_at=time.time()))
            progress(
                ScanProgress(
                    phase="fingerprinting",
                    completed=0,
                    total=2,
                    current_file="first.wav",
                    updated_at=time.time(),
                )
            )
        stage_one.wait(5.0)
        if progress is not None:
            progress(
                ScanProgress(
                    phase="fingerprinting",
                    completed=1,
                    total=2,
                    current_file="copy2.ogg",
                    updated_at=time.time(),
                )
            )
        finish.wait(5.0)
        analysis = analyze_database(db)
        return ScanOutcome(
            discovered=3,
            added=0,
            changed=0,
            pruned=0,
            processed=0,
            failed=0,
            groups=len(analysis.groups),
            discovery_errors=(),
            analysis=analysis,
        )

    monkeypatch.setattr(library_module, "run_scan", fake_run_scan)
    library_id = ui_scenario["library_id"]
    await user.open(f"/libraries/{library_id}")
    await user.should_see("Audio files")
    user.find("Scan again").click()
    try:
        assert await asyncio.to_thread(started.wait, 3.0)
        await user.should_see("Fingerprinting audio files", retries=30)
        phase_ids = {element.id for element in user.find("Fingerprinting audio files").elements}
        progress_ids = {element.id for element in user.find(ui.linear_progress).elements}
        timers = user.find(ui.timer).elements
        assert timers and any(timer.active for timer in timers)
        await asyncio.sleep(1.0)
        assert {
            element.id for element in user.find("Fingerprinting audio files").elements
        } & phase_ids
        assert {element.id for element in user.find(ui.linear_progress).elements} & progress_ids
        stage_one.set()
        await user.should_see("1 of 2 files", retries=30)
        assert {
            element.id for element in user.find("Fingerprinting audio files").elements
        } & phase_ids
        assert {element.id for element in user.find(ui.linear_progress).elements} & progress_ids
    finally:
        stage_one.set()
        finish.set()
    await user.should_see("Recommended keeper", retries=50)
    timers = user.find(ui.timer).elements
    assert all(not timer.active for timer in timers)


async def test_ui_failed_scan_shows_honest_message(
    user: Any, ui_scenario: dict[str, Any], monkeypatch: pytest.MonkeyPatch
) -> None:
    library_module = importlib.import_module("wavetwin.library")

    def failing_scan(db, root, progress=None, **kwargs):
        raise RuntimeError("simulated scan failure")

    monkeypatch.setattr(library_module, "run_scan", failing_scan)
    library_id = ui_scenario["library_id"]
    await user.open(f"/libraries/{library_id}")
    await user.should_see("Audio files")
    user.find("Scan again").click()
    await user.should_see("The last scan failed", retries=50)
    await user.should_see("simulated scan failure")
    await user.should_see("Some library data may already have been updated")
    await user.should_not_see("Existing library data is unchanged")


async def test_ui_double_click_confirm_restore_and_plan_are_ignored(
    user: Any, ui_scenario: dict[str, Any], monkeypatch: pytest.MonkeyPatch
) -> None:
    library_id = ui_scenario["library_id"]
    group_id = ui_scenario["group_id"]
    service = ui_scenario["service"]

    # Plan button double click.
    plan_started = threading.Event()
    plan_release = threading.Event()
    plan_calls = {"count": 0}
    original_plan = LibraryService.create_group_plan

    def slow_plan(self, group: str, keeper: int):
        plan_calls["count"] += 1
        plan_started.set()
        if not plan_release.wait(5.0):
            raise RuntimeError("timed out")
        return original_plan(self, group, keeper)

    monkeypatch.setattr(LibraryService, "create_group_plan", slow_plan)
    await user.open(f"/libraries/{library_id}/groups/{group_id}")
    await user.should_see("Review removal of other copies")
    review = user.find("Review removal of other copies")
    review.click()
    review.click()
    try:
        assert await asyncio.to_thread(plan_started.wait, 3.0)
    finally:
        plan_release.set()
    await user.should_see("remove 2 files", retries=30)
    assert plan_calls["count"] == 1
    monkeypatch.setattr(LibraryService, "create_group_plan", original_plan)

    # Confirm button double click.
    confirm_started = threading.Event()
    confirm_release = threading.Event()
    confirm_calls = {"count": 0}
    original_confirm = LibraryService.confirm_plan

    def slow_confirm(self, token: str, phrase: str):
        confirm_calls["count"] += 1
        confirm_started.set()
        if not confirm_release.wait(5.0):
            raise RuntimeError("timed out")
        return original_confirm(self, token, phrase)

    monkeypatch.setattr(LibraryService, "confirm_plan", slow_confirm)
    user.find(ui.input).type("remove 2 files")
    confirm = user.find("Move 2 files to quarantine")
    confirm.click()
    confirm.click()
    try:
        assert await asyncio.to_thread(confirm_started.wait, 3.0)
    finally:
        confirm_release.set()
    await user.should_see("Moved 2 files to quarantine.", retries=50)
    await user.should_not_see("Could not remove files")
    assert confirm_calls["count"] == 1
    monkeypatch.setattr(LibraryService, "confirm_plan", original_confirm)

    # Restore button double click on the batch that was just created.
    restore_started = threading.Event()
    restore_release = threading.Event()
    restore_calls = {"count": 0}
    original_restore = LibraryService.restore_batch

    def slow_restore(self, batch_id: str):
        restore_calls["count"] += 1
        restore_started.set()
        if not restore_release.wait(5.0):
            raise RuntimeError("timed out")
        return original_restore(self, batch_id)

    monkeypatch.setattr(LibraryService, "restore_batch", slow_restore)
    await user.open(f"/libraries/{library_id}/removed")
    await user.should_see("Restore 2 files")
    restore = user.find("Restore 2 files")
    restore.click()
    restore.click()
    try:
        assert await asyncio.to_thread(restore_started.wait, 3.0)
    finally:
        restore_release.set()
    await user.should_see("Restored 2 files to the original locations.", retries=50)
    await user.should_not_see("Could not restore this batch")
    assert restore_calls["count"] == 1
    assert len(service.db.all_tracks()) == 3


async def test_ui_home_scan_button_uses_typed_folder_path(
    user: Any, ui_scenario: dict[str, Any], tmp_path: Path
) -> None:
    target = tmp_path / "typed-folder"
    target.mkdir()
    expected_id = make_library_id(str(target.resolve()))
    await user.open("/")
    await user.should_see("Scan this folder")
    user.find(ui.input).clear().type(str(target))
    user.find("Scan this folder").click()
    await user.should_see("Scan again", retries=50)
    await user.should_see(str(target.resolve()), retries=50)
    assert user.back_history[-1] == f"/libraries/{expected_id}", (
        user.back_history,
        user.notify.messages,
    )


async def test_ui_bulk_eligibility_shows_skipped_missing_file_group(
    user: Any, ui_scenario: dict[str, Any]
) -> None:
    service = ui_scenario["service"]
    root = service.root
    other_fp = (31, 32, 33, 34, 35, 36, 37, 38, 39, 40)
    extra_dir = root / "extra"
    extra_dir.mkdir()
    first = extra_dir / "x.flac"
    second = extra_dir / "y.mp3"
    first.write_bytes(fingerprint_csv(other_fp))
    second.write_bytes(fingerprint_csv(other_fp))
    discovered = []
    for path in list(root.rglob("*")):
        if not path.is_file() or ".wavetwin" in path.parts:
            continue
        if path.suffix.lower() not in {".flac", ".mp3", ".ogg"}:
            continue
        info = os.lstat(path)
        discovered.append(
            DiscoveredFile(
                path=str(path),
                filename=path.name,
                size=info.st_size,
                mtime=info.st_mtime,
            )
        )
    service.db.sync_discovered(discovered)
    pending = {track.filename: track for track in service.db.pending_tracks()}
    for track in pending.values():
        service.db.mark_track_processed(
            track.id,
            fingerprint=other_fp,
            filename=track.filename,
            duration=10.0,
            bitrate=320_000,
            sample_rate=96_000,
            codec="flac",
            title="",
            artist="",
            album="",
        )
    second.unlink()
    expected_plan = service.create_bulk_plan()
    assert expected_plan.removal_count == 2
    library_id = ui_scenario["library_id"]
    await user.open(f"/libraries/{library_id}")
    await user.should_see("Review recommended removals (2 files)")
    await user.should_not_see("Review recommended removals (3 files)")
    await user.should_see("Skipped groups (1)")
    user.find("Skipped groups (1)").click()
    await user.should_see("y.mp3")
