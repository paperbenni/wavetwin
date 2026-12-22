"""Discovery, processing, grouping and real audio tool tests."""

from __future__ import annotations

import os
from dataclasses import replace
from pathlib import Path

import pytest

from tests.helpers import make_duplicate_library, make_wav
from wavetwin.audio import missing_audio_tools
from wavetwin.database import Database
from wavetwin.domain import (
    DiscoveredFile,
    Track,
    make_group_id,
)
from wavetwin.scanner import (
    analyze_tracks,
    discover_audio_files,
    process_track,
    run_scan,
)

requires_audio_tools = pytest.mark.skipif(
    bool(missing_audio_tools()), reason="fpcalc or ffprobe is not installed"
)


def synth(
    track_id: int,
    fingerprint: tuple[int, ...],
    *,
    duration: float = 10.0,
    path: str | None = None,
    bitrate: int = 320_000,
    sample_rate: int = 96_000,
    processed: bool = True,
) -> Track:
    path = path or f"/music/{track_id}.flac"
    return Track(
        id=track_id,
        path=path,
        filename=Path(path).name,
        size=1000,
        mtime=1.0,
        duration=duration,
        fingerprint=fingerprint,
        bitrate=bitrate,
        sample_rate=sample_rate,
        codec="flac",
        title="",
        artist="",
        album="",
        processed=processed,
        error=None,
    )


def test_discover_skips_hidden_symlinks_and_non_audio(tmp_path: Path) -> None:
    root = tmp_path / "music"
    root.mkdir()
    (root / "song.mp3").write_bytes(b"x")
    (root / "notes.txt").write_text("not audio")
    (root / ".hidden.mp3").write_bytes(b"x")
    (root / ".hidden_dir").mkdir()
    (root / ".hidden_dir" / "secret.mp3").write_bytes(b"x")
    (root / ".wavetwin" / "trash").mkdir(parents=True)
    (root / ".wavetwin" / "trash" / "old.mp3").write_bytes(b"x")
    nested = root / "nested"
    nested.mkdir()
    (nested / "UP.FLAC").write_bytes(b"x")
    (root / "link.mp3").symlink_to(root / "song.mp3")
    (root / "link_dir").symlink_to(nested)
    discovered, errors = discover_audio_files(root)
    assert errors == []
    relative = sorted(Path(item.path).relative_to(root).as_posix() for item in discovered)
    assert relative == ["nested/UP.FLAC", "song.mp3"]
    assert all(item.size == 1 for item in discovered)


def test_analyze_tracks_duration_and_ratio_boundaries() -> None:
    fp = (1, 2, 3, 4, 5)
    result = analyze_tracks(
        [
            synth(1, fp, duration=10.0),
            synth(2, fp, duration=13.0),
            synth(3, fp, duration=16.5),
        ]
    )
    assert len(result.groups) == 1
    assert result.groups[0].member_ids == (1, 2)
    assert result.groups[0].id == make_group_id([1, 2])
    unit = analyze_tracks(
        [
            synth(1, fp, duration=10.0),
            synth(2, (1, 2, 3, 4, 6), duration=10.0),
            synth(3, (9, 8, 7, 6, 5), duration=10.0),
        ]
    )
    assert unit.groups == ()


def test_analyze_tracks_ignores_unprocessed_and_missing_fingerprints() -> None:
    fp = (1, 2, 3)
    result = analyze_tracks(
        [
            synth(1, fp),
            synth(2, fp, processed=False),
            synth(3, (), processed=True),
        ]
    )
    assert result.groups == ()


def test_analyze_tracks_groups_are_deterministic_and_sorted() -> None:
    fp = (1, 2, 3)
    tracks = [synth(3, fp), synth(1, fp), synth(2, fp)]
    first = analyze_tracks(tracks)
    second = analyze_tracks(list(reversed(tracks)))
    assert first.groups[0].member_ids == (1, 2, 3)
    assert first.groups[0].id == second.groups[0].id
    assert first.groups[0].recommended_keeper_id == 1
    assert first.groups[0].reclaimable_bytes == 2000


def test_process_track_records_changed_file_error(tmp_path: Path) -> None:
    root = tmp_path / "music"
    root.mkdir()
    path = root / "changed.wav"
    path.write_bytes(b"hello")
    database = Database(tmp_path / "library.db")
    database.initialize()
    info = os.lstat(path)
    database.sync_discovered(
        [DiscoveredFile(str(path), "changed.wav", info.st_size, info.st_mtime)]
    )
    track = database.pending_tracks()[0]
    stale = replace(track, size=info.st_size + 1)
    error = process_track(database, root, stale)
    assert error is not None and "changed" in error
    failed = database.failed_tracks()
    assert len(failed) == 1
    assert failed[0].error == error
    assert failed[0].processed is False


@requires_audio_tools
def test_real_scan_fingerprints_groups_and_reports_progress(tmp_path: Path) -> None:
    root = tmp_path / "music"
    make_duplicate_library(root)
    database = Database(tmp_path / "library.db")
    database.initialize()
    events = []
    outcome = run_scan(database, root, events.append)
    phases = [event.phase for event in events]
    assert "discovering" in phases
    assert "fingerprinting" in phases
    assert "analyzing" in phases
    assert outcome.discovered == 3
    assert outcome.added == 3
    assert outcome.processed == 3
    assert outcome.failed == 0
    assert outcome.groups == 1
    group = outcome.analysis.groups[0]
    names = sorted(track.filename for track in group.tracks)
    assert names == ["first.wav", "second.wav"]
    keeper = group.keeper()
    assert keeper.id == group.recommended_keeper_id
    assert {track.filename for track in group.tracks} == {"first.wav", "second.wav"}
    assert "distinct.wav" not in {track.filename for track in group.tracks}
    progress_events = [event for event in events if event.phase == "fingerprinting"]
    assert progress_events[-1].completed == 3
    assert progress_events[-1].total == 3
    tracks = {track.filename: track for track in database.processed_tracks()}
    assert tracks["first.wav"].duration > 3.0
    assert tracks["first.wav"].sample_rate == 44100
    assert tracks["first.wav"].codec.startswith("pcm")
    assert tracks["first.wav"].bitrate > 0
    assert tracks["first.wav"].fingerprint


@requires_audio_tools
def test_real_scan_handles_failures_rescans_changes_pruning_and_pairs(
    tmp_path: Path,
) -> None:
    root = tmp_path / "music"
    files = make_duplicate_library(root)
    broken = root / "broken.wav"
    broken.write_text("this is not audio")
    database = Database(tmp_path / "library.db")
    database.initialize()
    first = run_scan(database, root)
    assert first.discovered == 4
    assert first.failed == 1
    assert first.groups == 1
    failed = database.failed_tracks()
    assert [track.filename for track in failed] == ["broken.wav"]
    assert failed[0].error
    # Mark a pair as false positive; changing a copy must drop that pair and regroup.
    group = first.analysis.groups[0]
    a, b = group.member_ids
    database.add_false_positives([(a, b)], "2026-01-01T00:00:00+00:00")
    second = run_scan(database, root)
    # False positive pair excludes the only edge; group disappears; broken.wav retried.
    assert second.failed == 1
    assert second.groups == 0
    # Make second.wav different and keep first.wav primitive; also prune distinct.wav.
    files["distinct"].unlink()
    make_wav(files["second"], seconds=9.0, freq=900.0, seed=11)
    third = run_scan(database, root)
    assert third.pruned == 1
    assert third.changed == 1
    assert database.false_positive_pairs() == set()
    assert all(track.filename != "distinct.wav" for track in database.all_tracks())
    assert third.groups == 0
    processed_names = {track.filename for track in database.processed_tracks()}
    assert "first.wav" in processed_names
    assert "second.wav" in processed_names
    assert "broken.wav" not in processed_names


@requires_audio_tools
def test_real_scan_prunes_vanished_duplicate_and_keeps_existing_group(tmp_path: Path) -> None:
    root = tmp_path / "music"
    files = make_duplicate_library(root)
    database = Database(tmp_path / "library.db")
    database.initialize()
    first = run_scan(database, root)
    assert first.groups == 1
    files["second"].unlink()
    second = run_scan(database, root)
    assert second.pruned == 1
    assert second.groups == 0
    assert all(track.filename != "second.wav" for track in database.all_tracks())
