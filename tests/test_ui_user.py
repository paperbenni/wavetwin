"""Interactive UI flow tests using the NiceGUI User simulation plugin."""

from __future__ import annotations

import asyncio
import importlib
from pathlib import Path
from typing import Any

import pytest
from nicegui import ui

from tests.helpers import SeedSpec, seed_library
from wavetwin.library import LibraryManager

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
