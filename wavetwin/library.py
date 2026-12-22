"""Library registry, per-library service, removal plans and safety validation."""

from __future__ import annotations

import json
import logging
import os
import secrets
import sqlite3
import tempfile
import threading
import time
from collections.abc import Callable, Generator
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from wavetwin.audio import fingerprint_file, probe_file, tool_input_path
from wavetwin.database import Database
from wavetwin.domain import (
    PLAN_TTL_SECONDS,
    AnalysisResult,
    AudioMetadata,
    AudioProcessingError,
    BulkEligibility,
    BulkGroupEligibility,
    ConfirmRejectedError,
    DuplicateGroup,
    FalsePositiveRecord,
    FileSnapshot,
    GroupNotFoundError,
    LibraryError,
    NoEligibleGroupsError,
    PathSafetyError,
    PlanGroup,
    PlanUnavailableError,
    RegistryEntry,
    RemovalNotAllowedError,
    RemovalPlan,
    RemovalResult,
    RemovalSnapshot,
    RestoreError,
    RestoreResult,
    ScanInProgressError,
    Track,
    TrackNotFound,
    TrashBatch,
    TrashEntry,
    TrashError,
    WaveTwinError,
    keeper_removal_members,
    make_library_id,
)
from wavetwin.formatting import utc_now, utc_now_iso
from wavetwin.paths import (
    FileIdentity,
    RootIdentity,
    inspect_file_under_root,
    open_verified_file,
    relative_path_for,
    resolve_library_root,
    safe_target_under,
    snapshot_identity,
    validate_relative_path,
    verify_library_root,
    verify_open_file_unchanged,
    verify_path_matches_snapshot,
)
from wavetwin.scanner import (
    ACTIVE_SCAN_PHASES,
    ScanOutcome,
    ScanProgress,
    analyze_database,
    run_scan,
)
from wavetwin.similarity import fingerprint_similarity, fingerprints_direct_match
from wavetwin.trash import (
    build_manifest,
    new_batch_name,
    quarantine_batch,
    reconcile_trash_batches_detailed,
    restore_batch_files,
    trash_root_for,
)

log = logging.getLogger(__name__)


def default_data_dir() -> Path:
    """Return the default per-user Wave Twin data directory."""
    return Path.home() / ".local" / "share" / "wavetwin"


def _coerce_nonnegative_int(value: object) -> int:
    if isinstance(value, bool):
        return int(value)
    if isinstance(value, (int, float)):
        try:
            return max(0, int(value))
        except (OverflowError, ValueError):
            return 0
    if isinstance(value, str):
        try:
            return max(0, int(value.strip()))
        except ValueError:
            return 0
    return 0


class LibraryManager:
    """Owns the library registry and creates one service per library."""

    def __init__(self, data_dir: str | Path | None = None) -> None:
        self.data_dir = (
            Path(data_dir).expanduser().resolve()
            if data_dir is not None
            else default_data_dir().resolve()
        )
        self.libraries_dir = self.data_dir / "libraries"
        self.registry_path = self.data_dir / "libraries.json"
        self._lock = threading.RLock()
        self._services: dict[str, LibraryService] = {}
        try:
            self.data_dir.mkdir(parents=True, exist_ok=True)
            self.libraries_dir.mkdir(parents=True, exist_ok=True)
        except OSError as exc:
            raise LibraryError(
                f"Could not create the data folder {self.data_dir}: {exc.strerror or exc}"
            ) from exc

    def _read_registry(self) -> dict[str, Any]:
        if not self.registry_path.exists():
            return {"version": 1, "libraries": {}}
        try:
            document = json.loads(self.registry_path.read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError) as exc:
            raise LibraryError(
                f"Could not read the library list at {self.registry_path}: {exc}"
            ) from exc
        if not isinstance(document, dict) or not isinstance(document.get("libraries"), dict):
            raise LibraryError(f"The library list at {self.registry_path} is damaged.")
        return document

    def _write_registry(self, document: dict[str, Any]) -> None:
        try:
            self.data_dir.mkdir(parents=True, exist_ok=True)
            descriptor, temporary_name = tempfile.mkstemp(
                prefix="libraries.", suffix=".tmp", dir=self.data_dir
            )
            temporary_path = Path(temporary_name)
            try:
                with os.fdopen(descriptor, "w", encoding="utf-8") as handle:
                    json.dump(document, handle, indent=2)
                    handle.write("\n")
                    handle.flush()
                    os.fsync(handle.fileno())
                os.replace(temporary_path, self.registry_path)
            except BaseException:
                temporary_path.unlink(missing_ok=True)
                raise
        except OSError as exc:
            raise LibraryError(
                f"Could not save the library list at {self.registry_path}: {exc.strerror or exc}"
            ) from exc

    @staticmethod
    def _entry_from_json(library_id: str, raw: Any) -> RegistryEntry:
        if not isinstance(raw, dict):
            raise LibraryError(f"The library entry {library_id} in the registry is damaged.")
        root = raw.get("root")
        if not isinstance(root, str) or not root.strip():
            raise LibraryError(f"The library entry {library_id} in the registry is damaged.")
        created_at = raw.get("created_at")
        last_opened_at = raw.get("last_opened_at")
        last_scan_at = raw.get("last_scan_at")
        return RegistryEntry(
            id=library_id,
            root=root,
            created_at=created_at if isinstance(created_at, str) else "",
            last_opened_at=last_opened_at if isinstance(last_opened_at, str) else "",
            last_scan_at=last_scan_at if isinstance(last_scan_at, str) else None,
            track_count=_coerce_nonnegative_int(raw.get("track_count")),
            group_count=_coerce_nonnegative_int(raw.get("group_count")),
        )

    def list_libraries(self) -> list[RegistryEntry]:
        """Return known libraries, most recently opened first.

        Malformed individual entries are skipped with a log warning instead of
        breaking the whole recent list.
        """
        with self._lock:
            document = self._read_registry()
            entries: list[RegistryEntry] = []
            for library_id, raw in document["libraries"].items():
                try:
                    entries.append(self._entry_from_json(str(library_id), raw))
                except LibraryError:
                    log.warning(
                        "Skipping damaged library registry entry %s", library_id, exc_info=True
                    )
        entries.sort(
            key=lambda entry: (entry.last_opened_at, entry.last_scan_at or "", entry.id),
            reverse=True,
        )
        return entries

    def open_library(self, root: str | Path) -> tuple[LibraryService, bool]:
        """Register and open a folder as a library.

        Returns the service and whether it was newly registered. Opening a new
        folder does not start a scan by itself; the caller decides that.
        """
        resolved = resolve_library_root(root)
        library_id = make_library_id(str(resolved))
        now = utc_now_iso()
        with self._lock:
            document = self._read_registry()
            libraries = document["libraries"]
            raw_existing = libraries.get(library_id)
            is_new = raw_existing is None
            if raw_existing is not None:
                entry = self._entry_from_json(library_id, raw_existing)
                if entry.root != str(resolved):
                    raise LibraryError(
                        "A different folder already uses this library id. "
                        "Choose another folder or remove the old registry entry."
                    )
                if not isinstance(raw_existing, dict):
                    raise LibraryError("The library registry entry is damaged.")
                raw_existing["last_opened_at"] = now
            else:
                libraries[library_id] = {
                    "id": library_id,
                    "root": str(resolved),
                    "created_at": now,
                    "last_opened_at": now,
                    "last_scan_at": None,
                    "track_count": 0,
                    "group_count": 0,
                }
            self._write_registry(document)
            service = self._services.get(library_id)
            if service is None:
                database = Database(self.libraries_dir / f"{library_id}.db")
                database.initialize()
                service = LibraryService(library_id, resolved, database, manager=self)
                self._services[library_id] = service
            return service, is_new

    def get_library(self, library_id: str) -> LibraryService | None:
        """Return a registered library service, or None for an unknown id."""
        with self._lock:
            cached = self._services.get(library_id)
            if cached is not None:
                return cached
            document = self._read_registry()
            raw = document["libraries"].get(library_id)
            if raw is None:
                return None
            entry = self._entry_from_json(library_id, raw)
            database = Database(self.libraries_dir / f"{library_id}.db")
            database.initialize()
            service = LibraryService(library_id, Path(entry.root), database, manager=self)
            self._services[library_id] = service
            return service

    def forget_library(self, library_id: str) -> bool:
        """Remove a library from the recent list. Files and quarantine are untouched.

        The scanning check and service removal happen atomically under the
        manager lock, and the service is marked forgotten under its own lock so
        a scan cannot start concurrently and be orphaned.
        """
        with self._lock:
            service = self._services.get(library_id)
            if service is not None:
                service.begin_forget()
            try:
                document = self._read_registry()
                existed = library_id in document["libraries"]
                if existed:
                    del document["libraries"][library_id]
                    self._write_registry(document)
            except BaseException:
                if service is not None:
                    service.cancel_forget()
                raise
            self._services.pop(library_id, None)
            return existed

    def update_summary(
        self,
        library_id: str,
        *,
        track_count: int,
        group_count: int,
        last_scan_at: str | None = None,
    ) -> None:
        """Persist cached library counts for the home page."""
        with self._lock:
            try:
                document = self._read_registry()
            except LibraryError:
                log.warning("Could not read registry while updating library summary", exc_info=True)
                return
            raw = document["libraries"].get(library_id)
            if not isinstance(raw, dict):
                return
            raw["track_count"] = _coerce_nonnegative_int(track_count)
            raw["group_count"] = _coerce_nonnegative_int(group_count)
            if last_scan_at is not None:
                raw["last_scan_at"] = last_scan_at
            try:
                self._write_registry(document)
            except LibraryError:
                log.warning(
                    "Could not write registry while updating library summary", exc_info=True
                )


@dataclass(frozen=True, slots=True)
class _VerifiedRemoval:
    snapshot: RemovalSnapshot
    track: Track
    fingerprint: tuple[int, ...]
    fpcalc_duration: float
    metadata: AudioMetadata | None
    file_snapshot: FileSnapshot


@dataclass(frozen=True, slots=True)
class _VerifiedGroup:
    plan_group: PlanGroup
    keeper: Track
    keeper_snapshot: FileSnapshot
    removals: tuple[_VerifiedRemoval, ...]


class LibraryService:
    """Authoritative runtime service for one library.

    Short-lived state locks guard in-memory cache, plans and scan flags, while
    a separate operation lock serializes destructive mutations and scan start
    so long fingerprint checks never block read-only event-loop helpers.
    The database stays the source of truth.
    """

    def __init__(
        self,
        library_id: str,
        root: Path,
        db: Database,
        *,
        manager: LibraryManager | None = None,
        clock: Callable[[], float] = time.monotonic,
        plan_ttl_seconds: float = PLAN_TTL_SECONDS,
    ) -> None:
        self.library_id = library_id
        self.root = Path(root)
        self.db = db
        self._manager = manager
        self._clock = clock
        self._plan_ttl_seconds = plan_ttl_seconds
        self._lock = threading.RLock()
        self._operation_lock = threading.RLock()
        self._root_identity: RootIdentity = verify_library_root(self.root)
        self._plans: dict[str, RemovalPlan] = {}
        self._analysis_cache: AnalysisResult | None = None
        self._scan_active = False
        self._scan_thread: threading.Thread | None = None
        self._scan_progress = ScanProgress(phase="idle")
        self._scan_warnings: tuple[str, ...] = ()
        self._last_outcome: ScanOutcome | None = None
        self._mutation_active = False
        self._forgotten = False
        self._reconcile_warnings: tuple[str, ...] = ()
        try:
            self._reconcile_trash_state()
        except (WaveTwinError, OSError, sqlite3.Error) as exc:
            message = f"Could not reconcile quarantine: {exc}"
            with self._lock:
                self._reconcile_warnings = (message,)
            log.warning(
                "Could not reconcile quarantine for library %s: %s",
                self.library_id,
                exc,
                exc_info=True,
            )

    def _reconcile_trash_state(self) -> bool:
        """Reconcile quarantine state and update cached warnings.

        Returns whether unresolved pending quarantine or restore recovery
        remains, which must block scans before discovery or pruning.
        """
        warnings, unresolved_pending = reconcile_trash_batches_detailed(
            self.root, self.db, self._root_identity
        )
        with self._lock:
            self._reconcile_warnings = tuple(warnings)
        for warning in warnings:
            log.warning("Quarantine reconciliation for %s: %s", self.library_id, warning)
        return unresolved_pending

    def root_identity(self) -> RootIdentity:
        """Return the captured device/inode identity of the library root."""
        return self._root_identity

    def reconcile_warnings(self) -> tuple[str, ...]:
        """Return startup reconciliation warnings for diagnostics and tests."""
        return self._reconcile_warnings

    def begin_forget(self) -> None:
        """Mark the service forgotten unless a scan or mutation is active."""
        with self._lock:
            if self._scan_active:
                raise ScanInProgressError("Cannot forget a library while a scan is running.")
            if self._mutation_active:
                raise ScanInProgressError(
                    "Cannot forget a library while a removal, restore or change is running."
                )
            self._forgotten = True

    def cancel_forget(self) -> None:
        """Undo begin_forget when updating the registry failed."""
        with self._lock:
            self._forgotten = False

    def _verify_root(self) -> RootIdentity:
        return verify_library_root(self.root, self._root_identity)

    # Scanning -------------------------------------------------------------

    def is_scanning(self) -> bool:
        """Return whether a scan is currently active."""
        with self._lock:
            return self._scan_active

    def scan_progress(self) -> ScanProgress:
        """Return the latest scan progress snapshot."""
        with self._lock:
            return self._scan_progress

    def scan_warnings(self) -> tuple[str, ...]:
        """Return discovery warnings from the most recent completed scan."""
        with self._lock:
            return self._scan_warnings

    def last_scan_outcome(self) -> ScanOutcome | None:
        """Return the outcome of the most recent successful scan."""
        with self._lock:
            return self._last_outcome

    def start_scan(self) -> None:
        """Start a background scan. Raises ScanInProgressError if one runs."""
        with self._operation_lock:
            with self._lock:
                if self._forgotten:
                    raise LibraryError("This library has been forgotten.")
                if self._mutation_active:
                    raise ScanInProgressError(
                        "Another library operation is running. Wait for it to finish first."
                    )
                if self._scan_active:
                    raise ScanInProgressError("A scan is already running for this library.")
                self._scan_active = True
            try:
                try:
                    self._verify_root()
                except PathSafetyError as exc:
                    raise LibraryError(str(exc)) from exc
                with self._lock:
                    if self._forgotten:
                        raise LibraryError("This library has been forgotten.")
                    self._scan_progress = ScanProgress(phase="discovering", updated_at=time.time())
                    self._scan_warnings = ()
                    self._scan_thread = threading.Thread(
                        target=self._run_scan,
                        name=f"wavetwin-scan-{self.library_id}",
                        daemon=True,
                    )
                    thread = self._scan_thread
                thread.start()
            except BaseException:
                with self._lock:
                    self._scan_active = False
                    self._scan_thread = None
                raise

    def wait_for_scan(self, timeout: float = 300.0) -> None:
        """Wait until the active scan thread finishes."""
        deadline = time.monotonic() + timeout
        while True:
            with self._lock:
                thread = self._scan_thread
            if thread is None:
                return
            remaining = deadline - time.monotonic()
            if remaining <= 0:
                raise LibraryError("Timed out while waiting for the scan to finish.")
            thread.join(min(remaining, 0.25))

    def _set_progress(self, progress: ScanProgress) -> None:
        with self._lock:
            if self._scan_active:
                self._scan_progress = progress

    def _update_summary_best_effort(self, group_count: int | None = None) -> None:
        if self._manager is None:
            return
        try:
            track_count = self.db.count_tracks()
        except Exception:
            log.warning("Could not count tracks for library summary", exc_info=True)
            return
        if group_count is None:
            try:
                group_count = len(self.analysis().groups)
            except Exception:
                log.warning("Could not count groups for library summary", exc_info=True)
                return
        try:
            self._manager.update_summary(
                self.library_id,
                track_count=track_count,
                group_count=group_count,
            )
        except Exception:
            log.warning("Could not update library summary", exc_info=True)

    def _run_scan(self) -> None:
        try:
            try:
                unresolved_pending = self._reconcile_trash_state()
            except (WaveTwinError, OSError, sqlite3.Error) as exc:
                message = f"Could not reconcile quarantine before scanning: {exc}"
                with self._lock:
                    self._reconcile_warnings = (message,)
                raise LibraryError(message) from exc
            if unresolved_pending:
                with self._lock:
                    reconcile_warnings = self._reconcile_warnings
                detail = f" First warning: {reconcile_warnings[0]}" if reconcile_warnings else ""
                raise LibraryError(
                    "Scan aborted because quarantine recovery is still pending. "
                    "Resolve the recovery warnings before scanning."
                    f"{detail}"
                )
            outcome = run_scan(
                self.db,
                self.root,
                self._set_progress,
                root_identity=self._root_identity,
            )
        except BaseException as exc:
            message = str(exc) or type(exc).__name__
            with self._lock:
                self._scan_active = False
                self._scan_thread = None
                self._scan_progress = ScanProgress(
                    phase="failed", message=message, updated_at=time.time()
                )
                self._analysis_cache = None
            if not isinstance(exc, Exception):
                raise
            log.warning("Scan failed for library %s: %s", self.library_id, exc)
            refreshed: AnalysisResult | None = None
            try:
                refreshed = analyze_database(self.db)
            except Exception:
                log.warning(
                    "Could not refresh analysis after failed scan for %s",
                    self.library_id,
                    exc_info=True,
                )
            else:
                with self._lock:
                    if self._analysis_cache is None:
                        self._analysis_cache = refreshed
            if refreshed is not None:
                self._update_summary_best_effort(len(refreshed.groups))
            return
        finished_at = utc_now_iso()
        with self._lock:
            self._analysis_cache = outcome.analysis
            self._last_outcome = outcome
            self._scan_warnings = outcome.discovery_errors
            self._scan_active = False
            self._scan_thread = None
            self._scan_progress = ScanProgress(
                phase="done",
                completed=outcome.processed,
                total=outcome.processed,
                updated_at=time.time(),
            )
        try:
            track_count = self.db.count_tracks()
        except Exception:
            log.warning("Could not count tracks after scan", exc_info=True)
            track_count = 0
        if self._manager is not None:
            self._manager.update_summary(
                self.library_id,
                track_count=track_count,
                group_count=len(outcome.analysis.groups),
                last_scan_at=finished_at,
            )

    @contextmanager
    def _mutation_section(
        self, scan_message: str = "A scan is running. Wait for it to finish first."
    ) -> Generator[None]:
        with self._operation_lock:
            with self._lock:
                if self._forgotten:
                    raise LibraryError("This library has been forgotten.")
                if self._scan_active:
                    raise ScanInProgressError(scan_message)
                self._mutation_active = True
            try:
                yield
            finally:
                with self._lock:
                    self._mutation_active = False

    # Analysis and reads ---------------------------------------------------

    def analysis(self) -> AnalysisResult:
        """Return current duplicate analysis, reusing a cache until data changes."""
        with self._lock:
            cached = self._analysis_cache
        if cached is not None:
            return cached
        analysis = analyze_database(self.db)
        with self._lock:
            if self._analysis_cache is None:
                self._analysis_cache = analysis
            return self._analysis_cache

    def _store_analysis_cache(self, analysis: AnalysisResult) -> None:
        with self._lock:
            self._analysis_cache = analysis

    def _invalidate_cache(self) -> None:
        with self._lock:
            self._analysis_cache = None

    def _refresh_analysis_after_commit(self) -> None:
        self._invalidate_cache()
        try:
            analysis = analyze_database(self.db)
        except Exception:
            log.warning(
                "Could not refresh analysis after commit for %s", self.library_id, exc_info=True
            )
            return
        self._store_analysis_cache(analysis)
        self._update_summary_best_effort(len(analysis.groups))

    def track_count(self) -> int:
        """Return the number of tracks recorded in the library."""
        return self.db.count_tracks()

    def failed_tracks(self) -> list[Track]:
        """Return tracks whose processing failed."""
        return self.db.failed_tracks()

    def get_track(self, track_id: int) -> Track | None:
        """Return a current track by id."""
        return self.db.get_track(track_id)

    def audio_file_for(self, track_id: int) -> Path:
        """Return the validated path of a current track for audio streaming."""
        track = self.db.get_track(track_id)
        if track is None:
            raise TrackNotFound("Audio file not found.")
        snapshot = inspect_file_under_root(self.root, track.path, expected_root=self._root_identity)
        return Path(snapshot.path)

    def get_trash_batch(self, batch_id: str) -> TrashBatch | None:
        """Return one quarantine batch from this library, or None."""
        return self.db.get_trash_batch(batch_id)

    def _purge_expired_plans_locked(self) -> None:
        now = self._clock()
        for token, plan in list(self._plans.items()):
            if now >= plan.expires_at:
                self._plans.pop(token, None)

    def _invalidate_bulk_plans_locked(self) -> None:
        for token, plan in list(self._plans.items()):
            if plan.bulk:
                self._plans.pop(token, None)

    def _new_plan_token_locked(self) -> str:
        while True:
            token = secrets.token_urlsafe(24)
            if token not in self._plans:
                return token

    # False positives ------------------------------------------------------

    def mark_group_false_positive(self, group_id: str) -> int:
        """Mark every intra-group pair as a false positive. Returns inserted pairs."""
        with self._mutation_section(
            "A scan is running. Wait for it to finish before marking false positives."
        ):
            analysis = analyze_database(self.db)
            group = analysis.find_group(group_id)
            if group is None:
                raise GroupNotFoundError(
                    "This duplicate group is no longer current. "
                    "Reload the library to see the latest duplicates."
                )
            pairs = [
                (group.member_ids[first], group.member_ids[second])
                for first in range(len(group.member_ids))
                for second in range(first + 1, len(group.member_ids))
            ]
            inserted = self.db.add_false_positives(pairs, utc_now_iso())
            self._refresh_analysis_after_commit()
            return inserted

    def unmark_false_positive(self, track_a: int, track_b: int) -> bool:
        """Remove one false-positive pair. Returns whether it was present."""
        with self._mutation_section(
            "A scan is running. Wait for it to finish before changing false positives."
        ):
            removed = self.db.remove_false_positive(track_a, track_b)
            if removed:
                self._refresh_analysis_after_commit()
            return removed

    def list_false_positives(self) -> list[FalsePositiveRecord]:
        """Return false-positive pairs with computed similarity for display."""
        stored = self.db.list_false_positives()
        return [
            FalsePositiveRecord(
                first=record.first,
                second=record.second,
                similarity=fingerprint_similarity(
                    record.first.fingerprint, record.second.fingerprint
                ),
                duration_diff=abs(record.first.duration - record.second.duration),
                created_at=record.created_at,
            )
            for record in stored
        ]

    # Removal plans --------------------------------------------------------

    def _snapshot_plan_group_locked(
        self, analysis: AnalysisResult, group: DuplicateGroup, keeper: Track
    ) -> PlanGroup:
        removals, reason = keeper_removal_members(analysis, group, keeper.id)
        if removals is None or reason is not None:
            raise RemovalNotAllowedError(reason or "This group cannot be removed safely.")
        try:
            keeper_snapshot = inspect_file_under_root(
                self.root, keeper.path, expected_root=self._root_identity
            )
            removal_snapshots: list[RemovalSnapshot] = []
            for track in removals:
                snapshot = inspect_file_under_root(
                    self.root, track.path, expected_root=self._root_identity
                )
                removal_snapshots.append(
                    RemovalSnapshot(
                        track_id=track.id,
                        path=track.path,
                        size=snapshot.size,
                        mtime=snapshot.mtime,
                    )
                )
        except PathSafetyError as exc:
            raise RemovalNotAllowedError(
                f"This group cannot be removed because a file is unavailable or unsafe: {exc}"
            ) from exc
        return PlanGroup(
            group_id=group.id,
            member_ids=group.member_ids,
            keeper_id=keeper.id,
            keeper_path=keeper.path,
            keeper_filename=keeper.filename,
            keeper_size=keeper_snapshot.size,
            keeper_mtime=keeper_snapshot.mtime,
            removals=tuple(removal_snapshots),
        )

    def _calculate_bulk_eligibility(self, analysis: AnalysisResult) -> BulkEligibility:
        results: list[BulkGroupEligibility] = []
        for group in analysis.groups:
            keeper = group.keeper()
            removals, reason = keeper_removal_members(analysis, group, keeper.id)
            if removals is None or reason is not None:
                results.append(
                    BulkGroupEligibility(
                        group=group,
                        keeper=keeper,
                        eligible=False,
                        reason=reason or "This group cannot be removed safely.",
                    )
                )
                continue
            try:
                plan_group = self._snapshot_plan_group_locked(analysis, group, keeper)
            except WaveTwinError as exc:
                results.append(
                    BulkGroupEligibility(
                        group=group,
                        keeper=keeper,
                        eligible=False,
                        reason=str(exc),
                    )
                )
                continue
            results.append(
                BulkGroupEligibility(
                    group=group,
                    keeper=keeper,
                    eligible=True,
                    reason=None,
                    plan_group=plan_group,
                )
            )
        return BulkEligibility(groups=tuple(results))

    def bulk_eligibility(self) -> BulkEligibility:
        """Return snapshot-aware bulk eligibility for every current group."""
        analysis = self.analysis()
        return self._calculate_bulk_eligibility(analysis)

    def create_group_plan(self, group_id: str, keeper_track_id: int) -> RemovalPlan:
        """Create a single-use plan to quarantine every other copy of a group."""
        with self._mutation_section(
            "A scan is running. Wait for it to finish before removing files."
        ):
            with self._lock:
                self._purge_expired_plans_locked()
            analysis = analyze_database(self.db)
            self._store_analysis_cache(analysis)
            group = analysis.find_group(group_id)
            if group is None:
                raise GroupNotFoundError(
                    "This duplicate group is no longer current. "
                    "Reload the library to see the latest duplicates."
                )
            keeper = group.track(keeper_track_id)
            if keeper is None:
                raise RemovalNotAllowedError(
                    "Choose one of the copies in this group as the keeper."
                )
            plan_group = self._snapshot_plan_group_locked(analysis, group, keeper)
            count = len(plan_group.removals)
            now = self._clock()
            with self._lock:
                token = self._new_plan_token_locked()
                plan = RemovalPlan(
                    token=token,
                    library_id=self.library_id,
                    groups=(plan_group,),
                    phrase=_removal_phrase(count),
                    created_at=now,
                    expires_at=now + self._plan_ttl_seconds,
                    bulk=False,
                )
                self._plans[token] = plan
            return plan

    def _build_bulk_plan_locked(self, eligibility: BulkEligibility) -> RemovalPlan:
        plan_groups = [
            item.plan_group for item in eligibility.eligible if item.plan_group is not None
        ]
        count = sum(len(group.removals) for group in plan_groups)
        now = self._clock()
        token = self._new_plan_token_locked()
        plan = RemovalPlan(
            token=token,
            library_id=self.library_id,
            groups=tuple(plan_groups),
            phrase=_removal_phrase(count),
            created_at=now,
            expires_at=now + self._plan_ttl_seconds,
            bulk=True,
        )
        self._plans[token] = plan
        return plan

    def _no_eligible_error(self, eligibility: BulkEligibility) -> NoEligibleGroupsError:
        message = (
            "No groups are eligible for one-step removal. Each group needs a "
            "recommended keeper that directly matches every other copy and all "
            "files must be available."
        )
        if eligibility.skipped:
            reason = eligibility.skipped[0].reason
            if reason:
                message += f" Example: {reason}"
        return NoEligibleGroupsError(message)

    def create_bulk_plan(self) -> RemovalPlan:
        """Create a plan removing recommended non-keepers from all eligible groups."""
        with self._mutation_section(
            "A scan is running. Wait for it to finish before removing files."
        ):
            with self._lock:
                self._purge_expired_plans_locked()
            analysis = analyze_database(self.db)
            self._store_analysis_cache(analysis)
            eligibility = self._calculate_bulk_eligibility(analysis)
            if not eligibility.eligible:
                raise self._no_eligible_error(eligibility)
            with self._lock:
                self._invalidate_bulk_plans_locked()
                return self._build_bulk_plan_locked(eligibility)

    def get_or_create_bulk_plan(self) -> RemovalPlan:
        """Return an active matching bulk plan without accumulating tokens."""
        with self._mutation_section(
            "A scan is running. Wait for it to finish before removing files."
        ):
            with self._lock:
                self._purge_expired_plans_locked()
            analysis = analyze_database(self.db)
            self._store_analysis_cache(analysis)
            eligibility = self._calculate_bulk_eligibility(analysis)
            if not eligibility.eligible:
                raise self._no_eligible_error(eligibility)
            plan_groups = tuple(
                item.plan_group for item in eligibility.eligible if item.plan_group is not None
            )
            now = self._clock()
            with self._lock:
                for plan in self._plans.values():
                    if plan.bulk and now < plan.expires_at and plan.groups == plan_groups:
                        return plan
                self._invalidate_bulk_plans_locked()
                return self._build_bulk_plan_locked(eligibility)

    def get_active_plan(self, token: str) -> RemovalPlan:
        """Return a live plan or raise PlanUnavailableError for stale tokens."""
        with self._lock:
            plan = self._plans.get(token)
            if plan is None:
                raise PlanUnavailableError(
                    "This removal review is no longer available. It may have expired, "
                    "already been confirmed, or the server restarted. No files were moved."
                )
            if self._clock() >= plan.expires_at:
                self._plans.pop(token, None)
                raise PlanUnavailableError("This removal review has expired. No files were moved.")
            return plan

    def _reserve_batch_name(self, now: Any) -> str:
        trash_root = trash_root_for(self.root)
        for _ in range(20):
            candidate = new_batch_name(now)
            if not os.path.lexists(trash_root / candidate) and not self.db.trash_batch_exists(
                candidate
            ):
                return candidate
        raise TrashError("Could not choose a fresh quarantine folder name.")

    def _validate_plan_against_analysis(
        self, plan: RemovalPlan
    ) -> list[tuple[PlanGroup, Track, list[tuple[RemovalSnapshot, Track, FileSnapshot]]]]:
        analysis = analyze_database(self.db)
        self._store_analysis_cache(analysis)
        work: list[tuple[PlanGroup, Track, list[tuple[RemovalSnapshot, Track, FileSnapshot]]]] = []
        for plan_group in plan.groups:
            group = analysis.find_group(plan_group.group_id)
            if group is None or set(group.member_ids) != set(plan_group.member_ids):
                raise ConfirmRejectedError(
                    "The duplicate group has changed since you reviewed it. "
                    "No files were moved. Return to the library to review the "
                    "current duplicates."
                )
            keeper = group.track(plan_group.keeper_id)
            if keeper is None or keeper.path != plan_group.keeper_path:
                raise ConfirmRejectedError(
                    "The keeper file has changed since you reviewed it. No files were moved."
                )
            expected_removal_ids = sorted(set(group.member_ids) - {plan_group.keeper_id})
            actual_removal_ids = sorted(snapshot.track_id for snapshot in plan_group.removals)
            if actual_removal_ids != expected_removal_ids:
                raise ConfirmRejectedError(
                    "The group contents changed since you reviewed it. No files were moved."
                )
            try:
                keeper_current = inspect_file_under_root(
                    self.root, keeper.path, expected_root=self._root_identity
                )
            except PathSafetyError as exc:
                raise ConfirmRejectedError(
                    f"The keeper file cannot be verified: {exc}. No files were moved."
                ) from exc
            if (
                keeper_current.size != plan_group.keeper_size
                or keeper_current.mtime != plan_group.keeper_mtime
            ):
                raise ConfirmRejectedError(
                    "The keeper file changed since you reviewed it. No files were moved."
                )
            removal_work: list[tuple[RemovalSnapshot, Track, FileSnapshot]] = []
            for snapshot in plan_group.removals:
                track = group.track(snapshot.track_id)
                if track is None or track.path != snapshot.path:
                    raise ConfirmRejectedError(
                        "A file path changed since you reviewed it. No files were moved."
                    )
                metrics = analysis.pair_for(plan_group.keeper_id, snapshot.track_id)
                if metrics is None or not metrics.direct or metrics.excluded:
                    raise ConfirmRejectedError(
                        f'"{track.filename}" no longer directly matches the keeper. '
                        "No files were moved."
                    )
                try:
                    current = inspect_file_under_root(
                        self.root, snapshot.path, expected_root=self._root_identity
                    )
                except PathSafetyError as exc:
                    raise ConfirmRejectedError(
                        f"A file cannot be verified: {exc}. No files were moved."
                    ) from exc
                if current.size != snapshot.size or current.mtime != snapshot.mtime:
                    raise ConfirmRejectedError(
                        f"The file changed since you reviewed it: {snapshot.path}. "
                        "No files were moved."
                    )
                removal_work.append((snapshot, track, current))
            work.append((plan_group, keeper, removal_work))
        return work

    def _verify_fresh_files(
        self,
        work: list[tuple[PlanGroup, Track, list[tuple[RemovalSnapshot, Track, FileSnapshot]]]],
    ) -> list[_VerifiedGroup]:
        verified_groups: list[_VerifiedGroup] = []
        for plan_group, keeper, removal_work in work:
            try:
                with open_verified_file(
                    self.root, keeper.path, expected_root=self._root_identity
                ) as (keeper_fd, keeper_initial):
                    if (
                        keeper_initial.size != plan_group.keeper_size
                        or keeper_initial.mtime != plan_group.keeper_mtime
                    ):
                        raise ConfirmRejectedError(
                            "The keeper file changed while it was being verified. "
                            "No files were moved."
                        )
                    keeper_tool_path = tool_input_path(keeper_fd, keeper.path)
                    try:
                        keeper_fingerprint, keeper_duration = fingerprint_file(keeper_tool_path)
                    except AudioProcessingError as exc:
                        raise ConfirmRejectedError(
                            f"Could not verify the keeper file {keeper.path}: {exc}. "
                            "No files were moved."
                        ) from exc
                    try:
                        verify_open_file_unchanged(keeper_fd, keeper_initial, keeper.path)
                        keeper_after = verify_path_matches_snapshot(
                            self.root,
                            keeper.path,
                            keeper_initial,
                            expected_root=self._root_identity,
                        )
                    except PathSafetyError as exc:
                        raise ConfirmRejectedError(
                            "The keeper file changed while it was being verified. "
                            "No files were moved."
                        ) from exc
                    if snapshot_identity(keeper_after) != snapshot_identity(keeper_initial):
                        raise ConfirmRejectedError(
                            "The keeper file changed while it was being verified. "
                            "No files were moved."
                        )
                    verified_removals: list[_VerifiedRemoval] = []
                    for snapshot, track, initial_snapshot in removal_work:
                        try:
                            with open_verified_file(
                                self.root,
                                snapshot.path,
                                expected_root=self._root_identity,
                            ) as (fd, opened_snapshot):
                                if snapshot_identity(opened_snapshot) != snapshot_identity(
                                    initial_snapshot
                                ):
                                    raise ConfirmRejectedError(
                                        "The file changed while it was being verified: "
                                        f"{snapshot.path}. No files were moved."
                                    )
                                tool_path = tool_input_path(fd, snapshot.path)
                                try:
                                    removal_fingerprint, removal_fpcalc_duration = fingerprint_file(
                                        tool_path
                                    )
                                except AudioProcessingError as exc:
                                    raise ConfirmRejectedError(
                                        f"Could not verify {snapshot.path}: {exc}. "
                                        "No files were moved."
                                    ) from exc
                                try:
                                    verify_open_file_unchanged(fd, opened_snapshot, snapshot.path)
                                    verify_path_matches_snapshot(
                                        self.root,
                                        snapshot.path,
                                        opened_snapshot,
                                        expected_root=self._root_identity,
                                    )
                                except PathSafetyError as exc:
                                    raise ConfirmRejectedError(
                                        f"The file changed while it was being verified: "
                                        f"{snapshot.path}. No files were moved."
                                    ) from exc
                                metadata: AudioMetadata | None
                                try:
                                    metadata = probe_file(tool_path)
                                except AudioProcessingError:
                                    metadata = None
                                try:
                                    verify_open_file_unchanged(fd, opened_snapshot, snapshot.path)
                                    after_snapshot = verify_path_matches_snapshot(
                                        self.root,
                                        snapshot.path,
                                        opened_snapshot,
                                        expected_root=self._root_identity,
                                    )
                                except PathSafetyError as exc:
                                    raise ConfirmRejectedError(
                                        f"The file changed while it was being verified: "
                                        f"{snapshot.path}. No files were moved."
                                    ) from exc
                                if snapshot_identity(after_snapshot) != snapshot_identity(
                                    opened_snapshot
                                ):
                                    raise ConfirmRejectedError(
                                        f"The file changed while it was being verified: "
                                        f"{snapshot.path}. No files were moved."
                                    )
                                if not fingerprints_direct_match(
                                    keeper_fingerprint,
                                    keeper_duration,
                                    removal_fingerprint,
                                    removal_fpcalc_duration,
                                ):
                                    raise ConfirmRejectedError(
                                        f"Fresh fingerprint check failed: {snapshot.path} "
                                        "no longer directly matches the keeper. "
                                        "No files were moved."
                                    )
                                verified_removals.append(
                                    _VerifiedRemoval(
                                        snapshot=snapshot,
                                        track=track,
                                        fingerprint=removal_fingerprint,
                                        fpcalc_duration=removal_fpcalc_duration,
                                        metadata=metadata,
                                        file_snapshot=after_snapshot,
                                    )
                                )
                        except PathSafetyError as exc:
                            raise ConfirmRejectedError(
                                f"A file cannot be verified: {exc}. No files were moved."
                            ) from exc
                    try:
                        verify_open_file_unchanged(keeper_fd, keeper_initial, keeper.path)
                        keeper_final = verify_path_matches_snapshot(
                            self.root,
                            keeper.path,
                            keeper_initial,
                            expected_root=self._root_identity,
                        )
                    except PathSafetyError as exc:
                        raise ConfirmRejectedError(
                            "The keeper file changed while its copies were verified. "
                            "No files were moved."
                        ) from exc
                    if snapshot_identity(keeper_final) != snapshot_identity(keeper_initial):
                        raise ConfirmRejectedError(
                            "The keeper file changed while its copies were verified. "
                            "No files were moved."
                        )
            except PathSafetyError as exc:
                raise ConfirmRejectedError(
                    f"The keeper file cannot be verified: {exc}. No files were moved."
                ) from exc
            verified_groups.append(
                _VerifiedGroup(
                    plan_group=plan_group,
                    keeper=keeper,
                    keeper_snapshot=keeper_initial,
                    removals=tuple(verified_removals),
                )
            )
        return verified_groups

    def confirm_plan(self, token: str, typed_phrase: str) -> RemovalResult:
        """Revalidate and execute a removal plan.

        Any attempt consumes the token. Every check runs before any file is
        moved; a validation failure moves zero files. A filesystem or database
        failure rolls back already-moved files, including on BaseException.
        """
        with self._operation_lock:
            with self._lock:
                plan = self._plans.pop(token, None)
                if plan is None:
                    raise PlanUnavailableError(
                        "This removal review is no longer available. It may have expired, "
                        "already been used, or the server restarted. No files were moved."
                    )
                if self._clock() >= plan.expires_at:
                    raise PlanUnavailableError(
                        "This removal review has expired. No files were moved."
                    )
                if self._forgotten:
                    raise LibraryError("This library has been forgotten.")
                if self._scan_active:
                    raise ConfirmRejectedError(
                        "A scan is running. Wait for it to finish, then create a new "
                        "removal review. No files were moved."
                    )
                self._mutation_active = True
            try:
                if typed_phrase != plan.phrase:
                    raise ConfirmRejectedError(
                        f'The confirmation text did not match. Type "{plan.phrase}" exactly. '
                        "No files were moved."
                    )
                work = self._validate_plan_against_analysis(plan)
                verified_groups = self._verify_fresh_files(work)

                now = utc_now()
                created_at = now.isoformat(timespec="seconds")
                batch_id = self._reserve_batch_name(now)
                entries: list[TrashEntry] = []
                keepers_manifest: list[dict[str, Any]] = []
                expected_files: dict[str, FileIdentity] = {}
                for verified in verified_groups:
                    keepers_manifest.append(
                        {
                            "track_id": verified.keeper.id,
                            "path": verified.keeper.path,
                            "filename": verified.keeper.filename,
                        }
                    )
                    for removal in verified.removals:
                        try:
                            relative = relative_path_for(self.root, removal.snapshot.path)
                        except PathSafetyError as exc:
                            raise ConfirmRejectedError(
                                f"A path changed since you reviewed it: {exc}. No files were moved."
                            ) from exc
                        metadata = removal.metadata
                        duration = (
                            metadata.duration
                            if metadata is not None and metadata.duration > 0
                            else (
                                removal.fpcalc_duration
                                if removal.fpcalc_duration > 0
                                else removal.track.duration
                            )
                        )
                        entries.append(
                            TrashEntry(
                                batch_id=batch_id,
                                original_track_id=removal.track.id,
                                original_path=removal.snapshot.path,
                                relative_path=relative,
                                filename=removal.track.filename,
                                size=removal.file_snapshot.size,
                                mtime=removal.file_snapshot.mtime,
                                duration=duration,
                                fingerprint=removal.fingerprint,
                                bitrate=(
                                    metadata.bitrate
                                    if metadata is not None
                                    else removal.track.bitrate
                                ),
                                sample_rate=(
                                    metadata.sample_rate
                                    if metadata is not None
                                    else removal.track.sample_rate
                                ),
                                codec=(
                                    metadata.codec if metadata is not None else removal.track.codec
                                ),
                                title=(
                                    metadata.title if metadata is not None else removal.track.title
                                ),
                                artist=(
                                    metadata.artist
                                    if metadata is not None
                                    else removal.track.artist
                                ),
                                album=(
                                    metadata.album if metadata is not None else removal.track.album
                                ),
                                metadata_fresh=metadata is not None,
                            )
                        )
                        expected_files[relative] = snapshot_identity(removal.file_snapshot)
                if len({entry.original_path for entry in entries}) != len(entries):
                    raise ConfirmRejectedError(
                        "The removal plan listed the same file more than once. No files were moved."
                    )
                total_bytes = sum(entry.size for entry in entries)
                if len(verified_groups) == 1:
                    keeper_summary = verified_groups[0].keeper.filename
                else:
                    keeper_summary = f"{len(verified_groups)} groups kept (recommended keepers)"
                batch = TrashBatch(
                    batch_id=batch_id,
                    created_at=created_at,
                    state="quarantined",
                    library_root=str(self.root),
                    total_bytes=total_bytes,
                    keeper_summary=keeper_summary,
                    restored_at=None,
                    entries=tuple(entries),
                )
                manifest = build_manifest(
                    batch_id=batch_id,
                    created_at=created_at,
                    library_root=str(self.root),
                    keepers=keepers_manifest,
                    entries=entries,
                )

                def commit_removals() -> None:
                    for verified in verified_groups:
                        try:
                            current_keeper = inspect_file_under_root(
                                self.root,
                                verified.keeper.path,
                                expected_root=self._root_identity,
                            )
                        except PathSafetyError as exc:
                            raise TrashError(
                                "The keeper file changed or became unavailable before the "
                                f"removal was recorded: {exc}. All files were moved back."
                            ) from exc
                        if snapshot_identity(current_keeper) != snapshot_identity(
                            verified.keeper_snapshot
                        ):
                            raise TrashError(
                                "The keeper file changed while files were being moved. "
                                "All files were moved back."
                            )
                    self.db.record_trash_batch(batch)

                def removals_committed() -> bool:
                    recorded = self.db.get_trash_batch(batch.batch_id)
                    if recorded is None or recorded.state != "quarantined":
                        return False
                    if sorted(entry.relative_path for entry in recorded.entries) != sorted(
                        entry.relative_path for entry in entries
                    ):
                        return False
                    if sorted(entry.original_track_id for entry in recorded.entries) != sorted(
                        entry.original_track_id for entry in entries
                    ):
                        return False
                    return all(
                        self.db.get_track(entry.original_track_id) is None for entry in entries
                    )

                try:
                    quarantine_batch(
                        self.root,
                        batch_id,
                        entries,
                        manifest,
                        commit_removals,
                        expected_root=self._root_identity,
                        expected_files=expected_files,
                        verify_commit=removals_committed,
                    )
                except BaseException:
                    self._invalidate_cache()
                    raise
            finally:
                with self._lock:
                    self._mutation_active = False
            self._refresh_analysis_after_commit()
            return RemovalResult(
                batch_id=batch_id,
                moved_count=len(entries),
                total_bytes=total_bytes,
            )

    # Trash history and restore -------------------------------------------

    def list_trash_batches(self) -> list[TrashBatch]:
        """Return quarantine batches newest first."""
        return self.db.list_trash_batches()

    def restore_batch(self, batch_id: str) -> RestoreResult:
        """Restore a quarantine batch all-or-nothing without overwriting anything."""
        with self._mutation_section(
            "A scan is running. Wait for it to finish before restoring files."
        ):
            batch = self.db.get_trash_batch(batch_id)
            if batch is None:
                raise RestoreError("That removal batch was not found in this library.")
            if batch.state != "quarantined":
                raise RestoreError("This removal batch has already been restored.")
            try:
                self._verify_root()
            except PathSafetyError as exc:
                raise RestoreError(
                    f"The library folder is not safe to restore into: {exc}"
                ) from exc
            target_paths: list[str] = []
            path_conflicts: list[str] = []
            for entry in batch.entries:
                try:
                    validate_relative_path(entry.relative_path)
                    target = safe_target_under(self.root, entry.relative_path)
                except PathSafetyError as exc:
                    path_conflicts.append(str(exc))
                    continue
                if str(target) != entry.original_path:
                    path_conflicts.append(
                        f"Recorded path does not match the library root: {entry.original_path}"
                    )
                    continue
                target_paths.append(str(target))
            for existing in self.db.paths_existing_in_tracks(target_paths):
                path_conflicts.append(
                    f"A track with this path is already in the library: {existing}"
                )
            restored_at = utc_now_iso()

            def restore_recorded() -> bool:
                recorded = self.db.get_trash_batch(batch.batch_id)
                if recorded is None or recorded.state != "restored":
                    return False
                if sorted(entry.relative_path for entry in recorded.entries) != sorted(
                    entry.relative_path for entry in batch.entries
                ):
                    return False
                existing = set(
                    self.db.paths_existing_in_tracks(
                        [entry.original_path for entry in batch.entries]
                    )
                )
                return existing == {entry.original_path for entry in batch.entries}

            try:
                try:
                    restore_batch_files(
                        self.root,
                        batch,
                        lambda: self.db.mark_batch_restored(
                            batch.batch_id, batch.entries, restored_at
                        ),
                        extra_conflicts=path_conflicts,
                        expected_root=self._root_identity,
                        verify_commit=restore_recorded,
                    )
                except PathSafetyError as exc:
                    raise RestoreError(
                        f"The library folder is not safe to restore into: {exc}"
                    ) from exc
            except BaseException:
                self._invalidate_cache()
                raise
            self._refresh_analysis_after_commit()
            return RestoreResult(
                batch_id=batch.batch_id,
                restored_count=len(batch.entries),
                target_paths=tuple(target_paths),
            )


def _removal_phrase(count: int) -> str:
    return f"remove {count} {'file' if count == 1 else 'files'}"


def is_scan_phase_active(progress: ScanProgress) -> bool:
    """Return whether a progress phase represents active scanning."""
    return progress.phase in ACTIVE_SCAN_PHASES
