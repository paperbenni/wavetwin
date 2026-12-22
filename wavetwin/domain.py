"""Core domain types, scoring rules and errors for Wave Twin.

The safety-critical rules live in this module and in :mod:`wavetwin.library`:
duplicate groups are built from non-excluded acoustic matches, and a copy can
only be quarantined when it directly matches the chosen keeper.
"""

from __future__ import annotations

import hashlib
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field

from wavetwin.formatting import (
    format_bitrate,
    format_sample_rate,
    format_size,
    removal_phrase,
)

AUDIO_EXTENSIONS = frozenset(
    {
        ".mp3",
        ".m4a",
        ".aac",
        ".ogg",
        ".opus",
        ".flac",
        ".wav",
        ".aiff",
        ".aif",
        ".wma",
        ".mp4",
        ".3gp",
        ".webm",
    }
)

SIMILARITY_THRESHOLD = 0.80
SIMILARITY_QUICK_THRESHOLD = 0.60
DURATION_TOLERANCE_SECONDS = 3.0
FINGERPRINT_MODE = "full-length-v1"

MAX_WORKERS = 2
PLAN_TTL_SECONDS = 900.0
GROUP_ID_LENGTH = 12
LIBRARY_ID_LENGTH = 12


class WaveTwinError(Exception):
    """Base class for errors that can be shown to the user."""


class LibraryError(WaveTwinError):
    """Library registry or library lookup failed."""


class InvalidLibraryRoot(LibraryError):
    """The requested library folder does not exist or is not a folder."""


class LibraryNotFound(LibraryError):
    """A library id is not present in the registry."""


class TrackNotFound(WaveTwinError):
    """A track id is not present in the library database."""


class AudioProcessingError(WaveTwinError):
    """Fingerprinting or metadata extraction failed for a file."""


class MissingToolsError(WaveTwinError):
    """One or more external audio tools are missing."""

    def __init__(self, missing: Sequence[str]) -> None:
        self.missing = tuple(missing)
        names = ", ".join(self.missing)
        super().__init__(f"Required audio tools are missing: {names}.")


class ScanInProgressError(WaveTwinError):
    """An operation cannot run while a scan is active."""


class GroupNotFoundError(WaveTwinError):
    """The requested duplicate group is no longer current."""


class NoEligibleGroupsError(WaveTwinError):
    """Bulk removal found no groups that can be removed safely in one step."""


class RemovalNotAllowedError(WaveTwinError):
    """A group and keeper combination cannot be removed safely."""


class PlanUnavailableError(WaveTwinError):
    """A removal plan is missing, expired or already consumed."""


class ConfirmRejectedError(WaveTwinError):
    """A confirmation attempt was rejected and zero files were moved."""


class PlanNotFoundError(WaveTwinError):
    """A removal plan token is unknown."""


class DatabaseError(WaveTwinError):
    """A library database operation failed."""


class PathSafetyError(WaveTwinError):
    """A path failed the library path safety checks."""


class FileMissingError(PathSafetyError):
    """A recorded file or folder no longer exists."""


class FileChangedError(PathSafetyError):
    """A file changed compared to the recorded snapshot."""


class TrashError(WaveTwinError):
    """Moving files to quarantine failed. Moves are rolled back when possible."""

    def __init__(self, message: str, rollback_errors: Sequence[str] = ()) -> None:
        self.rollback_errors = tuple(rollback_errors)
        super().__init__(message)


class RestoreError(WaveTwinError):
    """Restoring a batch failed. Completed moves are rolled back when possible."""

    def __init__(self, message: str, rollback_errors: Sequence[str] = ()) -> None:
        self.rollback_errors = tuple(rollback_errors)
        super().__init__(message)


class RestoreConflictError(RestoreError):
    """Restore preflight found conflicts. Nothing was moved."""

    def __init__(self, message: str, conflicts: Sequence[str]) -> None:
        self.conflicts = tuple(conflicts)
        super().__init__(message)


@dataclass(frozen=True, slots=True)
class Track:
    """A track row. Fingerprints are stored as a tuple of raw chromaprint integers."""

    id: int
    path: str
    filename: str
    size: int
    mtime: float
    duration: float
    fingerprint: tuple[int, ...]
    bitrate: int
    sample_rate: int
    codec: str
    title: str
    artist: str
    album: str
    processed: bool
    error: str | None


@dataclass(frozen=True, slots=True)
class DiscoveredFile:
    """An audio file discovered during a folder walk."""

    path: str
    filename: str
    size: int
    mtime: float


@dataclass(frozen=True, slots=True)
class AudioMetadata:
    """Metadata extracted from an audio file with ffprobe."""

    filename: str
    duration: float
    bitrate: int
    sample_rate: int
    codec: str
    title: str = ""
    artist: str = ""
    album: str = ""


@dataclass(frozen=True, slots=True)
class ScoreComponent:
    """One visible contribution to a quality score."""

    label: str
    points: float


@dataclass(frozen=True, slots=True)
class QualityBreakdown:
    """Total quality score and its visible components."""

    total: float
    format_points: float
    bitrate_points: float
    sample_rate_points: float
    size_points: float
    components: tuple[ScoreComponent, ...]


@dataclass(frozen=True, slots=True)
class PairMetrics:
    """Acoustic comparison for a pair of tracks in the same group."""

    track_a: int
    track_b: int
    ratio: float
    duration_diff: float
    direct: bool
    excluded: bool

    @property
    def key(self) -> tuple[int, int]:
        return (min(self.track_a, self.track_b), max(self.track_a, self.track_b))


@dataclass(frozen=True, slots=True)
class DuplicateGroup:
    """Connected component of duplicate tracks."""

    id: str
    member_ids: tuple[int, ...]
    tracks: tuple[Track, ...]
    recommended_keeper_id: int
    reclaimable_bytes: int

    def track(self, track_id: int) -> Track | None:
        for track in self.tracks:
            if track.id == track_id:
                return track
        return None

    def keeper(self) -> Track:
        keeper = self.track(self.recommended_keeper_id)
        if keeper is None:
            raise ValueError("Recommended keeper is not part of the group.")
        return keeper


@dataclass(frozen=True, slots=True)
class AnalysisResult:
    """Current duplicate analysis: groups plus pairwise metrics."""

    groups: tuple[DuplicateGroup, ...]
    pair_metrics: tuple[PairMetrics, ...] = field(default_factory=tuple)

    def find_group(self, group_id: str) -> DuplicateGroup | None:
        for group in self.groups:
            if group.id == group_id:
                return group
        return None

    def _pair_index(self) -> dict[tuple[int, int], PairMetrics]:
        return {metrics.key: metrics for metrics in self.pair_metrics}

    def pair_for(self, track_a: int, track_b: int) -> PairMetrics | None:
        key = (min(track_a, track_b), max(track_a, track_b))
        for metrics in self.pair_metrics:
            if metrics.key == key:
                return metrics
        return None


@dataclass(frozen=True, slots=True)
class StoredFalsePositive:
    """A persisted false-positive pair with its track rows."""

    first: Track
    second: Track
    created_at: str


@dataclass(frozen=True, slots=True)
class FalsePositiveRecord:
    """A persisted false-positive pair with computed similarity for display."""

    first: Track
    second: Track
    similarity: float
    duration_diff: float
    created_at: str


@dataclass(frozen=True, slots=True)
class TrashEntry:
    """One file inside a quarantine batch, with everything needed to restore it."""

    batch_id: str
    original_track_id: int
    original_path: str
    relative_path: str
    filename: str
    size: int
    mtime: float
    duration: float
    fingerprint: tuple[int, ...]
    bitrate: int
    sample_rate: int
    codec: str
    title: str
    artist: str
    album: str
    metadata_fresh: bool = True


@dataclass(frozen=True, slots=True)
class TrashBatch:
    """A quarantine batch and its entries."""

    batch_id: str
    created_at: str
    state: str
    library_root: str
    total_bytes: int
    keeper_summary: str
    restored_at: str | None
    entries: tuple[TrashEntry, ...]


@dataclass(frozen=True, slots=True)
class FileSnapshot:
    """Validated filesystem state for a file under the library root."""

    path: str
    size: int
    mtime: float
    device: int = 0
    inode: int = 0
    mtime_ns: int = 0


@dataclass(frozen=True, slots=True)
class RemovalSnapshot:
    """Captured state of a file selected for removal."""

    track_id: int
    path: str
    size: int
    mtime: float


@dataclass(frozen=True, slots=True)
class PlanGroup:
    """One group and keeper captured by a removal plan.

    The keeper can never be part of the removals, removal ids and paths are
    unique, and both keeper and removals must belong to the captured group.
    """

    group_id: str
    member_ids: tuple[int, ...]
    keeper_id: int
    keeper_path: str
    keeper_filename: str
    keeper_size: int
    keeper_mtime: float
    removals: tuple[RemovalSnapshot, ...]

    def __post_init__(self) -> None:
        if not self.group_id:
            raise ValueError("A plan group needs a group id.")
        removal_ids = [snapshot.track_id for snapshot in self.removals]
        if len(removal_ids) != len(set(removal_ids)):
            raise ValueError("A plan group cannot list a removal twice.")
        removal_paths = [snapshot.path for snapshot in self.removals]
        if len(removal_paths) != len(set(removal_paths)):
            raise ValueError("A plan group cannot list the same path twice.")
        if self.keeper_id in removal_ids:
            raise ValueError("The keeper cannot also be listed for removal.")
        expected_members = {self.keeper_id, *removal_ids}
        if set(self.member_ids) != expected_members or len(self.member_ids) != len(
            expected_members
        ):
            raise ValueError("Plan group members must match the keeper and removals.")


@dataclass(frozen=True, slots=True)
class BulkGroupEligibility:
    """Snapshot-aware eligibility of one duplicate group for bulk removal."""

    group: DuplicateGroup
    keeper: Track
    eligible: bool
    reason: str | None = None
    plan_group: PlanGroup | None = None

    @property
    def removal_count(self) -> int:
        if self.plan_group is None:
            return 0
        return len(self.plan_group.removals)


@dataclass(frozen=True, slots=True)
class BulkEligibility:
    """Eligibility for every current group, including skipped groups and reasons."""

    groups: tuple[BulkGroupEligibility, ...]

    @property
    def eligible(self) -> tuple[BulkGroupEligibility, ...]:
        return tuple(item for item in self.groups if item.eligible)

    @property
    def skipped(self) -> tuple[BulkGroupEligibility, ...]:
        return tuple(item for item in self.groups if not item.eligible)

    @property
    def removal_count(self) -> int:
        return sum(item.removal_count for item in self.eligible)

    @property
    def eligible_group_count(self) -> int:
        return len(self.eligible)


@dataclass(frozen=True, slots=True)
class RemovalPlan:
    """A short-lived, single-use removal plan stored in server memory."""

    token: str
    library_id: str
    groups: tuple[PlanGroup, ...]
    phrase: str
    created_at: float
    expires_at: float
    bulk: bool = False

    def __post_init__(self) -> None:
        if not self.token or not self.library_id:
            raise ValueError("A removal plan needs a token and library id.")
        if not self.groups:
            raise ValueError("A removal plan needs at least one group.")
        if self.expires_at < self.created_at:
            raise ValueError("A removal plan cannot expire before it was created.")
        removal_ids = [snapshot.track_id for group in self.groups for snapshot in group.removals]
        if len(removal_ids) != len(set(removal_ids)):
            raise ValueError("A removal plan cannot list a track twice.")
        removal_paths = [snapshot.path for group in self.groups for snapshot in group.removals]
        if len(removal_paths) != len(set(removal_paths)):
            raise ValueError("A removal plan cannot list a path twice.")
        if self.phrase != removal_phrase(len(removal_ids)):
            raise ValueError("The removal phrase does not match the plan count.")

    @property
    def removal_count(self) -> int:
        return sum(len(group.removals) for group in self.groups)

    @property
    def total_bytes(self) -> int:
        return sum(snapshot.size for group in self.groups for snapshot in group.removals)


@dataclass(frozen=True, slots=True)
class RemovalResult:
    """Result of a completed quarantine batch."""

    batch_id: str
    moved_count: int
    total_bytes: int


@dataclass(frozen=True, slots=True)
class RestoreResult:
    """Result of a completed restore."""

    batch_id: str
    restored_count: int
    target_paths: tuple[str, ...]


@dataclass(frozen=True, slots=True)
class RegistryEntry:
    """A known library in the registry file."""

    id: str
    root: str
    created_at: str
    last_opened_at: str
    last_scan_at: str | None
    track_count: int
    group_count: int


_LOSSLESS_SUFFIXES = frozenset({".flac", ".wav", ".aiff", ".aif", ".alac"})
_FORMAT_POINTS: Mapping[str, int] = {
    "lossless": 50,
    "opus": 35,
    "aac": 35,
    "mp3": 30,
    "ogg": 25,
    "other": 10,
}


def _format_family(path: str) -> tuple[str, str]:
    suffix = "." + path.rsplit(".", 1)[-1].lower() if "." in path else ""
    if suffix in _LOSSLESS_SUFFIXES:
        return "lossless", suffix.lstrip(".").upper()
    if suffix == ".opus":
        return "opus", "OPUS"
    if suffix in {".aac", ".m4a"}:
        return "aac", suffix.lstrip(".").upper()
    if suffix == ".mp3":
        return "mp3", "MP3"
    if suffix == ".ogg":
        return "ogg", "OGG"
    label = suffix.lstrip(".").upper() if suffix else "unknown"
    return "other", label


def quality_breakdown(track: Track) -> QualityBreakdown:
    """Compute the quality score with every component exposed.

    Format: lossless +50, opus/aac +35, mp3 +30, ogg +25, other +10.
    Bitrate: >=320k +30, >=256k +25, >=192k +20, >=128k +15, below +5.
    Sample rate: >=96k +20, >=48k +15, >=44.1k +10, below +5.
    File size: min(size / 100 MiB, 50), used as a tiebreaker.
    """
    family, _label = _format_family(track.path)
    format_score = float(_FORMAT_POINTS[family])

    bitrate = track.bitrate
    if bitrate <= 0:
        bitrate_points = 0.0
        bitrate_label = "Unknown"
    else:
        if bitrate >= 320_000:
            bitrate_points = 30.0
        elif bitrate >= 256_000:
            bitrate_points = 25.0
        elif bitrate >= 192_000:
            bitrate_points = 20.0
        elif bitrate >= 128_000:
            bitrate_points = 15.0
        else:
            bitrate_points = 5.0
        bitrate_label = format_bitrate(bitrate)

    sample_rate = track.sample_rate
    if sample_rate <= 0:
        sample_rate_points = 0.0
        sample_rate_label = "Unknown"
    else:
        if sample_rate >= 96_000:
            sample_rate_points = 20.0
        elif sample_rate >= 48_000:
            sample_rate_points = 15.0
        elif sample_rate >= 44_100:
            sample_rate_points = 10.0
        else:
            sample_rate_points = 5.0
        sample_rate_label = format_sample_rate(sample_rate)

    size_points = min(track.size / (100 * 1024 * 1024), 50.0)
    total = format_score + bitrate_points + sample_rate_points + size_points
    components = (
        ScoreComponent(f"Format ({_label})", format_score),
        ScoreComponent(f"Bitrate ({bitrate_label})", bitrate_points),
        ScoreComponent(f"Sample rate ({sample_rate_label})", sample_rate_points),
        ScoreComponent(f"File size ({format_size(track.size)})", size_points),
    )
    return QualityBreakdown(
        total=total,
        format_points=format_score,
        bitrate_points=bitrate_points,
        sample_rate_points=sample_rate_points,
        size_points=size_points,
        components=components,
    )


def quality_score(track: Track) -> float:
    """Return just the total quality score for a track."""
    return quality_breakdown(track).total


def recommend_keeper(tracks: Sequence[Track]) -> int:
    """Choose the highest scoring track. Ties are resolved by the lowest track id."""
    if not tracks:
        raise ValueError("Cannot recommend a keeper for an empty group.")
    best = min(tracks, key=lambda track: (-quality_score(track), track.id))
    return best.id


def reclaimable_bytes(tracks: Sequence[Track], keeper_id: int) -> int:
    """Return the bytes that could be reclaimed by keeping only the keeper."""
    return sum(track.size for track in tracks if track.id != keeper_id)


def make_group_id(track_ids: Sequence[int]) -> str:
    """Return the deterministic short hash of a sorted set of track ids."""
    joined = ",".join(str(value) for value in sorted(set(track_ids)))
    return hashlib.sha256(joined.encode("utf-8")).hexdigest()[:GROUP_ID_LENGTH]


def make_library_id(root: str) -> str:
    """Return the deterministic short hash of a resolved library root."""
    return hashlib.sha256(root.encode("utf-8")).hexdigest()[:LIBRARY_ID_LENGTH]


def keeper_removal_members(
    analysis: AnalysisResult, group: DuplicateGroup, keeper_id: int
) -> tuple[tuple[Track, ...] | None, str | None]:
    """Return the removable copies for a keeper, or a plain reason why not.

    Every other group member must directly match the keeper (ratio > 0.80 and
    duration difference <= 3.0 seconds) and must not be an excluded pair.
    """
    if group.track(keeper_id) is None:
        return None, "That copy is not part of this group."
    removals: list[Track] = []
    for track in group.tracks:
        if track.id == keeper_id:
            continue
        metrics = analysis.pair_for(keeper_id, track.id)
        if metrics is None:
            return None, f"{track.filename} has not been compared with this copy."
        if metrics.excluded:
            return None, f"{track.filename} is marked as a false positive with this copy."
        if not metrics.direct:
            return None, (
                f"{track.filename} does not directly match this copy "
                f"({metrics.ratio * 100:.1f}% similarity, "
                f"{metrics.duration_diff:.1f} s duration difference)."
            )
        removals.append(track)
    return tuple(removals), None


def bulk_eligible_groups(analysis: AnalysisResult) -> list[tuple[DuplicateGroup, Track]]:
    """Return groups whose recommended keeper directly matches every other member."""
    eligible: list[tuple[DuplicateGroup, Track]] = []
    for group in analysis.groups:
        keeper = group.keeper()
        removals, reason = keeper_removal_members(analysis, group, keeper.id)
        if removals is not None and reason is None and len(removals) == len(group.tracks) - 1:
            eligible.append((group, keeper))
    return eligible
