"""Markdown report and legacy CLI tests."""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path

import pytest

from tests.helpers import make_duplicate_library
from wavetwin.audio import missing_audio_tools
from wavetwin.database import Database
from wavetwin.domain import Track, make_group_id
from wavetwin.report import generate_report, render_report
from wavetwin.scanner import analyze_tracks

requires_audio_tools = pytest.mark.skipif(
    bool(missing_audio_tools()), reason="fpcalc or ffprobe is not installed"
)


def _tracks() -> list[Track]:
    fp = (1, 2, 3, 4, 5)
    return [
        Track(
            id=1,
            path="/music/a|pipe.flac",
            filename="a|pipe.flac",
            size=1024,
            mtime=1.0,
            duration=10.0,
            fingerprint=fp,
            bitrate=320000,
            sample_rate=96000,
            codec="flac",
            title="Song Title",
            artist="Artist",
            album="Album",
            processed=True,
            error=None,
        ),
        Track(
            id=2,
            path="/music/b.mp3",
            filename="b.mp3",
            size=512,
            mtime=1.0,
            duration=10.2,
            fingerprint=fp,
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


def test_render_report_contains_groups_scores_and_escaped_paths() -> None:
    analysis = analyze_tracks(_tracks())
    text = render_report(analysis, "/music")
    assert text.startswith("# Wave Twin duplicate report")
    assert "Library: `/music`" in text
    assert "Found 1 duplicate groups." in text
    assert "Potential space saving:" in text
    assert "## Group 1: Song Title" in text
    assert make_group_id([1, 2]) in text
    assert "Recommended keeper: `/music/a|pipe.flac`" in text
    assert "Quality score:" in text
    assert "Format (FLAC) +50" in text
    assert "a\\|pipe.flac" in text
    assert "| Yes |" in text
    assert "| No |" in text


def test_render_report_empty_and_generate_file(tmp_path: Path) -> None:
    empty = analyze_tracks([])
    assert "No duplicate groups were found." in render_report(empty)
    destination = tmp_path / "nested" / "report.md"
    returned = generate_report(analyze_tracks(_tracks()), destination, "/music")
    assert returned == destination
    assert destination.read_text().startswith("# Wave Twin duplicate report")


def test_cli_help_and_version() -> None:
    help_result = subprocess.run(
        [sys.executable, "-m", "wavetwin", "--help"],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert help_result.returncode == 0
    assert "wavetwin web" in help_result.stdout
    web_help = subprocess.run(
        [sys.executable, "-m", "wavetwin", "web", "--help"],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert web_help.returncode == 0
    assert "--no-auth" in web_help.stdout
    version = subprocess.run(
        [sys.executable, "-m", "wavetwin", "--version"],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert version.returncode == 0
    assert "0.2.0" in version.stdout
    web_version = subprocess.run(
        [sys.executable, "-m", "wavetwin", "web", "--version"],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert web_version.returncode == 0
    assert "0.2.0" in web_version.stdout


def test_cli_legacy_missing_directory_returns_error(tmp_path: Path) -> None:
    if missing_audio_tools():
        pytest.skip("fpcalc or ffprobe is not installed")
    result = subprocess.run(
        [sys.executable, "-m", "wavetwin", str(tmp_path / "missing")],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert result.returncode == 1
    assert "not found" in result.stderr.lower()


@requires_audio_tools
def test_cli_legacy_scan_writes_database_and_report(tmp_path: Path) -> None:
    root = tmp_path / "music"
    make_duplicate_library(root)
    db_file = tmp_path / "scan.db"
    report_file = tmp_path / "report.md"
    result = subprocess.run(
        [
            sys.executable,
            "-m",
            "wavetwin",
            str(root),
            "--db",
            str(db_file),
            "--report",
            str(report_file),
        ],
        capture_output=True,
        text=True,
        timeout=120,
        check=False,
    )
    assert result.returncode == 0, result.stderr
    assert "Found 1 duplicate groups" in result.stdout
    assert "Report saved to" in result.stdout
    assert db_file.exists()
    assert report_file.exists()
    report_text = report_file.read_text()
    assert "Wave Twin duplicate report" in report_text
    assert "Group 1:" in report_text
    assert "first.wav" in report_text
    assert "second.wav" in report_text
    # Rescanning an unchanged library does not smear duplicate reports.
    second = subprocess.run(
        [
            sys.executable,
            "-m",
            "wavetwin",
            str(root),
            "--db",
            str(db_file),
            "--report",
            str(report_file),
        ],
        capture_output=True,
        text=True,
        timeout=120,
        check=False,
    )
    assert second.returncode == 0, second.stderr
    assert "new: 0, changed: 0, removed: 0" in second.stdout
    assert "Found 1 duplicate groups" in second.stdout
    database = Database(db_file)
    assert len(database.processed_tracks()) == 3
