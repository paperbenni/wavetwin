"""Shared fixtures for Wave Twin tests."""

from __future__ import annotations

from pathlib import Path

import pytest


@pytest.fixture
def fake_fpcalc(monkeypatch: pytest.MonkeyPatch):
    """Replace fresh fpcalc calls with a deterministic parser of CSV test files.

    Synthetic service tests write fingerprints as comma-separated integers into
    the audio files, so fresh verification reads the current file content.
    """

    def fake_fingerprint(path: str | Path) -> tuple[tuple[int, ...], float]:
        text = Path(path).read_text(encoding="utf-8")
        values = tuple(int(part.strip()) for part in text.split(",") if part.strip())
        return values, 10.0

    monkeypatch.setattr("wavetwin.library.fingerprint_file", fake_fingerprint)
    monkeypatch.setattr("wavetwin.trash.fingerprint_file", fake_fingerprint)
    return fake_fingerprint
