"""Directory discovery, background-safe processing and duplicate analysis."""

from __future__ import annotations

import logging
import os
import stat
import time
from collections.abc import Callable, Sequence
from concurrent.futures import ThreadPoolExecutor, as_completed
from dataclasses import dataclass
from difflib import SequenceMatcher
from pathlib import Path
from typing import Literal

from wavetwin.audio import fingerprint_file, probe_file, tool_input_path
from wavetwin.database import Database
from wavetwin.domain import (
    AUDIO_EXTENSIONS,
    DURATION_TOLERANCE_SECONDS,
    MAX_WORKERS,
    SIMILARITY_QUICK_THRESHOLD,
    SIMILARITY_THRESHOLD,
    AnalysisResult,
    AudioProcessingError,
    DiscoveredFile,
    DuplicateGroup,
    PairMetrics,
    PathSafetyError,
    Track,
    WaveTwinError,
    make_group_id,
    quality_score,
    reclaimable_bytes,
    recommend_keeper,
)
from wavetwin.paths import (
    RootIdentity,
    open_verified_file,
    snapshot_identity,
    verify_library_root,
    verify_open_file_unchanged,
    verify_path_matches_snapshot,
)
from wavetwin.similarity import fingerprint_similarity

log = logging.getLogger(__name__)

ScanPhase = Literal["idle", "discovering", "fingerprinting", "analyzing", "done", "failed"]
ACTIVE_SCAN_PHASES = frozenset({"discovering", "fingerprinting", "analyzing"})


@dataclass(frozen=True, slots=True)
class ScanProgress:
    """Immutable progress snapshot polled by the web UI."""

    phase: ScanPhase = "idle"
    completed: int = 0
    total: int = 0
    current_file: str = ""
    message: str = ""
    updated_at: float = 0.0


@dataclass(frozen=True, slots=True)
class ScanOutcome:
    """Summary and analysis produced by one complete scan."""

    discovered: int
    added: int
    changed: int
    pruned: int
    processed: int
    failed: int
    groups: int
    discovery_errors: tuple[str, ...]
    analysis: AnalysisResult


ProgressCallback = Callable[[ScanProgress], None]


def discover_audio_files(
    root: Path, *, expected_root: RootIdentity | None = None
) -> tuple[list[DiscoveredFile], list[str]]:
    """Walk the library root without following symlinks and find audio files.

    Hidden files and folders (including .wavetwin), symlinks and non-regular
    files are skipped. Unreadable folders are returned as plain warnings. The
    root itself must be a real, resolved directory before and after the walk.
    """
    root = Path(root)
    identity = verify_library_root(root, expected_root)
    discovered: list[DiscoveredFile] = []
    errors: list[str] = []

    def on_walk_error(error: OSError) -> None:
        location = error.filename or str(root)
        errors.append(f"Cannot read folder {location}: {error.strerror or error}")

    for dirpath, dirnames, filenames in os.walk(root, followlinks=False, onerror=on_walk_error):
        kept_dirs: list[str] = []
        for name in sorted(dirnames):
            if name.startswith("."):
                continue
            full = os.path.join(dirpath, name)
            try:
                if os.path.islink(full):
                    continue
            except OSError:
                continue
            kept_dirs.append(name)
        dirnames[:] = kept_dirs
        for name in sorted(filenames):
            if name.startswith("."):
                continue
            extension = os.path.splitext(name)[1].lower()
            if extension not in AUDIO_EXTENSIONS:
                continue
            full = os.path.join(dirpath, name)
            try:
                info = os.lstat(full)
            except OSError as error:
                errors.append(f"Cannot inspect {full}: {error.strerror or error}")
                continue
            if stat.S_ISLNK(info.st_mode) or not stat.S_ISREG(info.st_mode):
                continue
            discovered.append(
                DiscoveredFile(
                    path=full,
                    filename=name,
                    size=info.st_size,
                    mtime=info.st_mtime,
                )
            )
    verify_library_root(root, identity)
    return discovered, errors


def process_track(
    db: Database, root: Path, track: Track, *, root_identity: RootIdentity | None = None
) -> str | None:
    """Fingerprint and probe one track, recording either success or an error.

    Returns None on success or a short error description on failure. The file
    identity, size and mtime are checked before and after external tools run.
    """
    try:
        with open_verified_file(root, track.path, expected_root=root_identity) as (
            fd,
            snapshot,
        ):
            if snapshot.size != track.size or snapshot.mtime != track.mtime:
                raise AudioProcessingError(
                    "The file changed while it was being scanned; it will be retried next scan."
                )
            tool_path = tool_input_path(fd, track.path)
            fingerprint, fpcalc_duration = fingerprint_file(tool_path)
            verify_open_file_unchanged(fd, snapshot, track.path)
            verify_path_matches_snapshot(root, track.path, snapshot, expected_root=root_identity)
            metadata = probe_file(tool_path)
            verify_open_file_unchanged(fd, snapshot, track.path)
            after_snapshot = verify_path_matches_snapshot(
                root, track.path, snapshot, expected_root=root_identity
            )
            if snapshot_identity(after_snapshot) != snapshot_identity(snapshot):
                raise AudioProcessingError(
                    "The file changed while it was being scanned; it will be retried next scan."
                )
            duration = metadata.duration if metadata.duration > 0 else fpcalc_duration
            db.mark_track_processed(
                track.id,
                fingerprint=fingerprint,
                filename=track.filename,
                duration=duration,
                bitrate=metadata.bitrate,
                sample_rate=metadata.sample_rate,
                codec=metadata.codec,
                title=metadata.title,
                artist=metadata.artist,
                album=metadata.album,
            )
        return None
    except (AudioProcessingError, PathSafetyError) as exc:
        message = str(exc)
    except WaveTwinError as exc:
        message = str(exc)
    except Exception as exc:  # keep one bad file from stopping the scan
        log.exception("Unexpected error while processing %s", track.path)
        message = f"Unexpected processing error: {type(exc).__name__}: {exc}"
    try:
        db.mark_track_failed(track.id, message)
    except WaveTwinError as exc:
        log.exception("Could not record processing error for %s", track.path)
        return f"{message} (could not record error: {exc})"
    return message


def analyze_database(db: Database) -> AnalysisResult:
    """Analyze all processed tracks using persisted false-positive pairs."""
    tracks = db.processed_tracks()
    excluded = {(min(a, b), max(a, b)) for a, b in db.false_positive_pairs()}
    return analyze_tracks(tracks, excluded)


def analyze_tracks(
    tracks: Sequence[Track], excluded_pairs: set[tuple[int, int]] | None = None
) -> AnalysisResult:
    """Build duplicate groups with union-find over non-excluded direct matches.

    Pairs match when their durations differ by at most 3.0 seconds and the
    SequenceMatcher ratio of raw fingerprints is strictly above 0.80 after the
    0.60 quick_ratio prefilter. Excluded false-positive pairs never connect
    tracks. Pair metrics for every pair inside a group are retained so the UI
    can show transitive links that are not direct matches.
    """
    excluded = excluded_pairs or set()
    ordered = sorted(
        (track for track in tracks if track.processed and track.fingerprint),
        key=lambda track: (track.duration, track.id),
    )
    count = len(ordered)
    parent = list(range(count))

    def find(index: int) -> int:
        while parent[index] != index:
            parent[index] = parent[parent[index]]
            index = parent[index]
        return index

    def union(left: int, right: int) -> None:
        left_root = find(left)
        right_root = find(right)
        if left_root != right_root:
            parent[right_root] = left_root

    for i in range(count):
        first = ordered[i]
        for j in range(i + 1, count):
            second = ordered[j]
            if second.duration - first.duration > DURATION_TOLERANCE_SECONDS:
                break
            key = (min(first.id, second.id), max(first.id, second.id))
            if key in excluded:
                continue
            matcher = SequenceMatcher(None, first.fingerprint, second.fingerprint)
            if matcher.quick_ratio() < SIMILARITY_QUICK_THRESHOLD:
                continue
            if matcher.ratio() > SIMILARITY_THRESHOLD:
                union(i, j)

    components: dict[int, list[Track]] = {}
    for index, track in enumerate(ordered):
        components.setdefault(find(index), []).append(track)

    groups: list[DuplicateGroup] = []
    pair_metrics: list[PairMetrics] = []
    for members in components.values():
        if len(members) < 2:
            continue
        members.sort(key=lambda track: track.id)
        member_ids = tuple(track.id for track in members)
        for first_index, first in enumerate(members):
            for second in members[first_index + 1 :]:
                key = (min(first.id, second.id), max(first.id, second.id))
                ratio = fingerprint_similarity(first.fingerprint, second.fingerprint)
                duration_diff = abs(first.duration - second.duration)
                direct = (
                    ratio > SIMILARITY_THRESHOLD
                    and duration_diff <= DURATION_TOLERANCE_SECONDS
                    and bool(first.fingerprint)
                    and bool(second.fingerprint)
                )
                pair_metrics.append(
                    PairMetrics(
                        track_a=key[0],
                        track_b=key[1],
                        ratio=ratio,
                        duration_diff=duration_diff,
                        direct=direct,
                        excluded=key in excluded,
                    )
                )
        keeper_id = recommend_keeper(members)
        groups.append(
            DuplicateGroup(
                id=make_group_id(member_ids),
                member_ids=member_ids,
                tracks=tuple(members),
                recommended_keeper_id=keeper_id,
                reclaimable_bytes=reclaimable_bytes(members, keeper_id),
            )
        )
    groups.sort(key=lambda group: (-group.reclaimable_bytes, group.id))
    pair_metrics.sort(key=lambda metrics: (metrics.track_a, metrics.track_b))
    return AnalysisResult(groups=tuple(groups), pair_metrics=tuple(pair_metrics))


def run_scan(
    db: Database,
    root: Path,
    progress: ProgressCallback | None = None,
    *,
    max_workers: int = MAX_WORKERS,
    root_identity: RootIdentity | None = None,
) -> ScanOutcome:
    """Run a complete scan: discover, synchronize, fingerprint and analyze."""
    root = Path(root)
    identity = verify_library_root(root, root_identity)
    emit = progress or (lambda _progress: None)

    def emit_progress(
        phase: ScanPhase,
        *,
        completed: int = 0,
        total: int = 0,
        current_file: str = "",
    ) -> None:
        emit(
            ScanProgress(
                phase=phase,
                completed=completed,
                total=total,
                current_file=current_file,
                updated_at=time.time(),
            )
        )

    emit_progress("discovering")
    files, discovery_errors = discover_audio_files(root, expected_root=identity)
    verify_library_root(root, identity)
    sync_result = db.sync_discovered(files)
    pending = db.pending_tracks()
    total = len(pending)
    emit_progress("fingerprinting", completed=0, total=total)
    failed = 0
    if pending:
        with ThreadPoolExecutor(
            max_workers=max_workers, thread_name_prefix="wavetwin-fingerprint"
        ) as pool:
            future_to_track = {
                pool.submit(process_track, db, root, track, root_identity=identity): track
                for track in pending
            }
            for completed, future in enumerate(as_completed(future_to_track), start=1):
                track = future_to_track[future]
                try:
                    error = future.result()
                except Exception as exc:
                    log.exception("Worker crashed while processing %s", track.path)
                    error = f"Unexpected processing error: {type(exc).__name__}: {exc}"
                    try:
                        db.mark_track_failed(track.id, error)
                    except WaveTwinError:
                        log.exception("Could not record worker failure for %s", track.path)
                if error is not None:
                    failed += 1
                emit_progress(
                    "fingerprinting",
                    completed=completed,
                    total=total,
                    current_file=track.filename,
                )
    emit_progress("analyzing", completed=total, total=total)
    verify_library_root(root, identity)
    analysis = analyze_database(db)
    return ScanOutcome(
        discovered=len(files),
        added=sync_result.added,
        changed=sync_result.changed,
        pruned=sync_result.pruned,
        processed=total - failed,
        failed=failed,
        groups=len(analysis.groups),
        discovery_errors=tuple(discovery_errors),
        analysis=analysis,
    )


def track_score(track: Track) -> float:
    """Expose the quality score for callers that do not need the breakdown."""
    return quality_score(track)
