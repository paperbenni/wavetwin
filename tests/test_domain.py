"""Domain rules: quality scoring, group ids, similarity and eligibility."""

from __future__ import annotations

from wavetwin.domain import (
    AnalysisResult,
    DuplicateGroup,
    Track,
    bulk_eligible_groups,
    keeper_removal_members,
    make_group_id,
    quality_breakdown,
    reclaimable_bytes,
    recommend_keeper,
)
from wavetwin.formatting import (
    format_bitrate,
    format_duration,
    format_points,
    format_sample_rate,
    format_size,
    format_timestamp,
    pluralize_files,
    removal_phrase,
)
from wavetwin.scanner import analyze_tracks
from wavetwin.similarity import fingerprint_similarity, fingerprints_direct_match


def track(
    track_id: int,
    path: str,
    *,
    size: int = 1024,
    duration: float = 10.0,
    fingerprint: tuple[int, ...] = (1, 2, 3, 4, 5),
    bitrate: int = 320_000,
    sample_rate: int = 44_100,
    codec: str = "flac",
    processed: bool = True,
) -> Track:
    return Track(
        id=track_id,
        path=path,
        filename=path.rsplit("/", 1)[-1],
        size=size,
        mtime=1.0,
        duration=duration,
        fingerprint=fingerprint,
        bitrate=bitrate,
        sample_rate=sample_rate,
        codec=codec,
        title="",
        artist="",
        album="",
        processed=processed,
        error=None,
    )


def test_quality_breakdown_weights_and_components() -> None:
    hundred_mb = 100 * 1024 * 1024
    best = track(
        1,
        "/music/song.flac",
        size=hundred_mb,
        bitrate=320_000,
        sample_rate=96_000,
    )
    breakdown = quality_breakdown(best)
    assert breakdown.format_points == 50
    assert breakdown.bitrate_points == 30
    assert breakdown.sample_rate_points == 20
    assert breakdown.size_points == 1.0
    assert breakdown.total == 101.0
    labels = [component.label for component in breakdown.components]
    assert labels == [
        "Format (FLAC)",
        "Bitrate (320 kbps)",
        "Sample rate (96 kHz)",
        "File size (100.0 MB)",
    ]
    assert [component.points for component in breakdown.components] == [50, 30, 20, 1.0]


def test_quality_breakdown_thresholds() -> None:
    cases = [
        ("/a.opus", 256_000, 48_000, 35, 25, 15),
        ("/a.m4a", 192_000, 44_100, 35, 20, 10),
        ("/a.mp3", 128_000, 22_050, 30, 15, 5),
        ("/a.ogg", 64_000, 0, 25, 5, 0),
        ("/a.wav", 0, 0, 50, 0, 0),
        ("/a.txt", 0, 0, 10, 0, 0),
    ]
    for path, bitrate, sample_rate, fmt, br, sr in cases:
        result = quality_breakdown(track(1, path, size=0, bitrate=bitrate, sample_rate=sample_rate))
        assert result.format_points == fmt, path
        assert result.bitrate_points == br, path
        assert result.sample_rate_points == sr, path
        assert result.size_points == 0
        assert result.total == fmt + br + sr


def test_quality_size_fraction_and_cap() -> None:
    small = quality_breakdown(track(1, "/a.mp3", size=10 * 1024 * 1024, bitrate=0, sample_rate=0))
    assert small.size_points == 0.1
    huge = quality_breakdown(
        track(1, "/a.mp3", size=5 * 1024 * 1024 * 1024, bitrate=0, sample_rate=0)
    )
    assert huge.size_points == 50.0


def test_recommend_keeper_prefers_quality_then_lowest_id() -> None:
    mp3 = track(1, "/a.mp3", bitrate=128_000, sample_rate=44_100)
    flac = track(2, "/b.flac", bitrate=320_000, sample_rate=96_000)
    assert recommend_keeper([mp3, flac]) == 2
    tie_a = track(5, "/a.flac", bitrate=320_000, sample_rate=96_000)
    tie_b = track(3, "/b.flac", bitrate=320_000, sample_rate=96_000)
    assert recommend_keeper([tie_a, tie_b]) == 3
    assert reclaimable_bytes([tie_a, tie_b], 3) == tie_a.size


def test_group_id_is_deterministic_and_order_independent() -> None:
    assert make_group_id([3, 1, 2]) == make_group_id([1, 2, 3])
    assert make_group_id([1, 2, 3]) != make_group_id([1, 2, 4])
    assert len(make_group_id([1, 2])) == 12


def test_direct_match_thresholds_and_prefilter() -> None:
    assert fingerprints_direct_match((1, 2, 3, 4, 5), 10.0, (1, 2, 3, 4, 5), 13.0)
    assert not fingerprints_direct_match((1, 2, 3, 4, 5), 10.0, (1, 2, 3, 4, 5), 13.01)
    # Four of five matched items give roughly 0.8, which is not strictly above 0.80.
    assert not fingerprints_direct_match((1, 2, 3, 4, 5), 10.0, (1, 2, 3, 4, 6), 10.0)
    assert fingerprints_direct_match((1, 2, 3, 4, 5), 10.0, (1, 2, 3, 4, 5, 6), 10.0)
    assert not fingerprints_direct_match((), 10.0, (1, 2, 3), 10.0)
    assert not fingerprints_direct_match((1, 2, 3), 10.0, (9, 8, 7), 10.0)
    assert fingerprint_similarity((1, 2, 3), (1, 2, 3)) == 1.0
    assert fingerprint_similarity((), (1,)) == 0.0


def test_analyze_tracks_transitive_group_and_non_direct_pair() -> None:
    base = (1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
    a = track(1, "/a.mp3", fingerprint=base, duration=10.0)
    b = track(2, "/b.mp3", fingerprint=(*base[:-1], 99), duration=10.5)
    c = track(3, "/c.mp3", fingerprint=(88, *base[1:-1], 99), duration=10.2)
    # A-B differ in one item (direct), B-C differ in one item (direct),
    # A-C differ in two items: ratio 0.8 exactly, not strictly above 0.80.
    result = analyze_tracks([a, b, c])
    assert len(result.groups) == 1
    group = result.groups[0]
    assert group.member_ids == (1, 2, 3)
    assert group.id == make_group_id([1, 2, 3])
    ab = result.pair_for(1, 2)
    bc = result.pair_for(2, 3)
    ac = result.pair_for(1, 3)
    assert ab is not None and ab.direct
    assert bc is not None and bc.direct
    assert ac is not None and not ac.direct
    removals, reason = keeper_removal_members(result, group, 1)
    assert removals is None and reason is not None
    removals, reason = keeper_removal_members(result, group, 2)
    assert reason is None and removals is not None and {t.id for t in removals} == {1, 3}
    removals, reason = keeper_removal_members(result, group, 99)
    assert removals is None and "not part" in (reason or "")


def test_false_positive_exclusion_splits_groups_and_bulk_eligibility() -> None:
    fp = (1, 2, 3, 4, 5)
    tracks = [
        track(1, "/a.flac", fingerprint=fp, bitrate=320_000, sample_rate=96_000),
        track(2, "/b.mp3", fingerprint=fp, bitrate=128_000, sample_rate=44_100),
        track(3, "/c.ogg", fingerprint=fp, bitrate=128_000, sample_rate=44_100),
    ]
    full = analyze_tracks(tracks)
    assert len(full.groups) == 1
    assert full.groups[0].recommended_keeper_id == 1
    eligible = bulk_eligible_groups(full)
    assert len(eligible) == 1
    # Exclude every pair touching track 3: track 3 drops out of the group.
    split = analyze_tracks(tracks, {(1, 3), (2, 3)})
    assert len(split.groups) == 1
    assert split.groups[0].member_ids == (1, 2)
    # Excluding only one edge keeps all three connected through the others.
    partial = analyze_tracks(tracks, {(1, 2)})
    assert len(partial.groups) == 1
    assert partial.groups[0].member_ids == (1, 2, 3)
    pair = partial.pair_for(1, 2)
    assert pair is not None and pair.excluded and pair.direct
    removals, reason = keeper_removal_members(partial, partial.groups[0], 1)
    assert removals is None and "false positive" in (reason or "")


def test_bulk_eligible_requires_every_other_member_to_match_recommended_keeper() -> None:
    base = (1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
    # Highest score on the bridge track so the recommended keeper matches both.
    bridge = track(2, "/bridge.flac", fingerprint=(*base[:-1], 99), duration=10.0)
    low_a = track(
        1,
        "/a.mp3",
        fingerprint=base,
        duration=10.0,
        bitrate=128_000,
        sample_rate=44_100,
    )
    low_c = track(
        3,
        "/c.ogg",
        fingerprint=(88, *base[1:-1], 99),
        duration=10.0,
        bitrate=128_000,
        sample_rate=44_100,
    )
    result = analyze_tracks([low_a, bridge, low_c])
    assert result.groups[0].recommended_keeper_id == 2
    eligible = bulk_eligible_groups(result)
    assert len(eligible) == 1
    assert eligible[0][1].id == 2
    # If the recommended keeper were the non-direct endpoint, bulk would skip it.
    group = result.groups[0]
    forced = DuplicateGroup(
        id=group.id,
        member_ids=group.member_ids,
        tracks=group.tracks,
        recommended_keeper_id=1,
        reclaimable_bytes=group.reclaimable_bytes,
    )
    forced_analysis = AnalysisResult(groups=(forced,), pair_metrics=result.pair_metrics)
    assert bulk_eligible_groups(forced_analysis) == []


def test_formatting_helpers_and_pluralization() -> None:
    assert format_size(0) == "0 B"
    assert format_size(1536) == "1.5 KB"
    assert format_size(5 * 1024 * 1024) == "5.0 MB"
    assert format_bitrate(0) == "Unknown"
    assert format_bitrate(320_000) == "320 kbps"
    assert format_bitrate(950_400) == "950 kbps"
    assert format_sample_rate(0) == "Unknown"
    assert format_sample_rate(44_100) == "44.1 kHz"
    assert format_sample_rate(48_000) == "48 kHz"
    assert format_duration(9.25) == "9.2 s"
    assert format_duration(125.0) == "2:05"
    assert format_points(50.0) == "50"
    assert format_points(0.25) == "0.2"
    assert format_timestamp(None) == "Never"
    assert format_timestamp("2026-12-22T20:36:00+00:00") == "2026-12-22 20:36 UTC"
    assert format_timestamp("bad") == "bad"
    assert pluralize_files(1) == "1 file"
    assert pluralize_files(2) == "2 files"
    assert removal_phrase(1) == "remove 1 file"
    assert removal_phrase(3) == "remove 3 files"
