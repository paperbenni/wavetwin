"""NiceGUI web interface for Wave Twin.

Page functions render from the authoritative LibraryService on every request
and every event. The server validates all destructive actions; browser state
is never trusted. Blocking database, fingerprint, filesystem and plan work is
offloaded with nicegui.run.io_bound so the event loop, websocket and /healthz
stay responsive. Registration happens once per server process via register_web()
before ui.run().
"""

from __future__ import annotations

import contextlib
import logging
import mimetypes
import os
import secrets
import threading
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Literal
from urllib.parse import quote

from fastapi import Request
from fastapi.responses import FileResponse, HTMLResponse, JSONResponse, RedirectResponse, Response
from nicegui import app, run, ui

from wavetwin.auth import (
    COOKIE_MAX_AGE,
    AuthMiddleware,
    SessionStore,
    build_session_cookie,
    cookie_value,
    has_valid_session,
    is_https_request,
    keys_match,
    render_login_page,
    sanitize_next,
)
from wavetwin.domain import (
    AnalysisResult,
    BulkEligibility,
    FileMissingError,
    PathSafetyError,
    RegistryEntry,
    RemovalPlan,
    RestoreConflictError,
    RestoreError,
    Track,
    TrackNotFound,
    WaveTwinError,
    keeper_removal_members,
    quality_breakdown,
)
from wavetwin.formatting import (
    format_bitrate,
    format_duration,
    format_points,
    format_sample_rate,
    format_size,
    format_timestamp,
    pluralize_files,
)
from wavetwin.library import LibraryManager, LibraryService
from wavetwin.paths import relative_path_for
from wavetwin.scanner import ACTIVE_SCAN_PHASES, ScanProgress

log = logging.getLogger(__name__)

_MEDIA_TYPES: dict[str, str] = {
    ".mp3": "audio/mpeg",
    ".m4a": "audio/mp4",
    ".aac": "audio/aac",
    ".ogg": "audio/ogg",
    ".opus": "audio/ogg",
    ".flac": "audio/flac",
    ".wav": "audio/wav",
    ".aiff": "audio/aiff",
    ".aif": "audio/aiff",
    ".wma": "audio/x-ms-wma",
    ".mp4": "audio/mp4",
    ".3gp": "audio/3gpp",
    ".webm": "audio/webm",
}

_SCAN_PHASE_LABELS = {
    "discovering": "Discovering audio files",
    "fingerprinting": "Fingerprinting audio files",
    "analyzing": "Analyzing duplicates",
}


class NoticeStore:
    """Short-lived server-side flash notices keyed by opaque tokens."""

    def __init__(self, ttl_seconds: float = 300.0) -> None:
        self._ttl = ttl_seconds
        self._lock = threading.Lock()
        self._items: dict[str, tuple[str, float, str]] = {}

    def _prune_locked(self, now: float) -> None:
        expired = [token for token, (_, expiry, _) in self._items.items() if expiry <= now]
        for token in expired:
            self._items.pop(token, None)

    def issue(self, library_id: str, message: str) -> str:
        """Store a notice for one library and return its opaque token."""
        token = secrets.token_urlsafe(18)
        now = time.monotonic()
        with self._lock:
            self._prune_locked(now)
            self._items[token] = (library_id, now + self._ttl, message)
        return token

    def consume(self, token: str | None, library_id: str) -> str | None:
        """Consume and return a notice token belonging to this library."""
        if not token:
            return None
        now = time.monotonic()
        with self._lock:
            self._prune_locked(now)
            item = self._items.get(token)
            if item is None:
                return None
            item_library, expiry, message = item
            if expiry <= now:
                self._items.pop(token, None)
                return None
            if item_library != library_id:
                return None
            self._items.pop(token, None)
            return message


@dataclass(frozen=True, slots=True)
class _BrowseData:
    current: Path
    browse_error: str | None
    subdirs: tuple[Path, ...]
    list_error: str | None


@dataclass(frozen=True, slots=True)
class _LibraryViewData:
    scanning: bool
    progress: ScanProgress
    analysis: AnalysisResult | None
    failed: tuple[Track, ...]
    track_count: int
    warnings: tuple[str, ...]
    reconcile_warnings: tuple[str, ...]
    eligibility: BulkEligibility | None
    error: str | None


@dataclass(frozen=True, slots=True)
class _LibraryPageData:
    view: _LibraryViewData
    removed_count: int | None
    removal_exists: bool


def media_type_for_audio(path: str | Path) -> str:
    """Return an explicit audio media type for streaming."""
    suffix = Path(path).suffix.lower()
    if suffix in _MEDIA_TYPES:
        return _MEDIA_TYPES[suffix]
    guessed, _encoding = mimetypes.guess_type(str(path))
    return guessed or "application/octet-stream"


def _page_column() -> Any:
    return ui.column().classes("w-full max-w-4xl mx-auto p-4 gap-4")


def _header(
    title: str,
    subtitle: str | None = None,
    back_target: tuple[str, str] | None = None,
) -> None:
    with ui.row().classes("w-full items-start justify-between gap-3 flex-wrap"):
        with ui.column().classes("gap-0 min-w-0 flex-1"):
            ui.label(title).classes("text-2xl font-medium break-words")
            if subtitle:
                ui.label(subtitle).classes("text-sm text-gray-600 break-words")
        if back_target is not None:
            label, target = back_target
            ui.button(label, on_click=lambda url=target: ui.navigate.to(url)).props("flat")


def _message_card(title: str, message: str) -> None:
    with ui.card().classes("w-full"):
        ui.label(title).classes("text-lg font-medium")
        ui.label(message).classes("text-sm break-words")


def _error_card(title: str, message: str, details: list[str] | None = None) -> None:
    with ui.card().classes("w-full"):
        ui.label(title).classes("text-lg font-medium")
        ui.label(message).classes("text-sm break-words")
        if details:
            for detail in details:
                ui.label(detail).classes("text-sm break-words")


def _missing_library() -> None:
    with ui.card().classes("w-full"):
        ui.label("Library not found").classes("text-lg font-medium")
        ui.label(
            "This library is not in the recent list. It may have been forgotten, "
            "or the data folder is different."
        ).classes("text-sm text-gray-600")
        ui.button("Back to home", on_click=lambda: ui.navigate.to("/")).props("unelevated")


def _stat_card(label: str, value: str) -> None:
    with ui.card().classes("flex-1 min-w-[140px]"):
        ui.label(value).classes("text-2xl font-medium")
        ui.label(label).classes("text-sm text-gray-600")


def _two_column_table(
    first_label: str,
    second_label: str,
    rows: list[dict[str, str]],
    *,
    first_key: str,
    second_key: str,
) -> None:
    columns = [
        {"name": first_key, "label": first_label, "field": first_key, "align": "left"},
        {"name": second_key, "label": second_label, "field": second_key, "align": "left"},
    ]
    ui.table(columns=columns, rows=rows, row_key=first_key).classes("w-full").props(
        "flat dense hide-bottom wrap-cells"
    )


def _format_kind(track: Track) -> str:
    suffix = Path(track.path).suffix.lstrip(".").upper()
    if suffix:
        return suffix
    return track.codec.upper() if track.codec else "Unknown"


def _relative_folder(root: Path, path: str) -> str:
    try:
        relative = relative_path_for(root, path)
    except PathSafetyError:
        return str(Path(path).parent)
    parent = str(Path(relative).parent)
    if parent in {"", "."}:
        return "Library root"
    return parent


def _keeper_option_label(root: Path, track: Track, recommended: bool) -> str:
    folder = _relative_folder(root, track.path)
    suffix = " (Recommended)" if recommended else ""
    return f"{track.filename} · {folder}{suffix}"


def _move_button_label(count: int) -> str:
    return f"Move {pluralize_files(count)} to quarantine"


def _ui_alive(element: Any) -> bool:
    try:
        return not bool(getattr(element, "is_deleted", True))
    except Exception:
        return False


def _set_busy(button: Any, busy: bool) -> None:
    if not _ui_alive(button):
        return
    try:
        button.set_enabled(not busy)
        if busy:
            button.props("loading")
        else:
            button.props(remove="loading")
    except Exception:
        log.debug("Could not update button busy state", exc_info=True)


def _navigate(url: str) -> None:
    try:
        ui.navigate.to(url)
    except Exception:
        log.debug("Could not navigate to %s", url, exc_info=True)


NotifyType = Literal["positive", "negative", "warning", "info", "ongoing"]


def _notify(message: str, *, type: NotifyType = "info") -> None:
    try:
        client = ui.context.client
        if bool(getattr(client, "is_deleted", False)):
            return
        ui.notify(message, type=type)
    except Exception:
        log.debug("Could not notify client", exc_info=True)


def _async_click_handler(callback: Any, *args: Any) -> Any:
    async def handler() -> None:
        await callback(*args)

    return handler


async def _load_service(
    manager: LibraryManager, library_id: str
) -> tuple[LibraryService | None, str | None]:
    try:
        service = await run.io_bound(manager.get_library, library_id)
    except WaveTwinError as exc:
        return None, str(exc)
    return service, None


def _draw_service_error(service: LibraryService | None, error: str | None) -> None:
    if error is not None:
        _message_card("Could not open library", error)
    elif service is None:
        _missing_library()


def _resolve_browse_dir(browse: str | None) -> _BrowseData:
    home = Path.home()
    default_dir = home if home.is_dir() else Path("/")
    current = default_dir
    browse_error: str | None = None
    if browse:
        candidate = Path(browse).expanduser()
        try:
            resolved = candidate.resolve(strict=True)
            if not resolved.is_dir():
                raise NotADirectoryError(str(resolved))
            current = resolved
        except (OSError, RuntimeError):
            browse_error = f"Could not open folder: {candidate}"
    subdirs: list[Path] = []
    list_error: str | None = None
    try:
        with os.scandir(current) as entries:
            for entry in entries:
                if entry.name.startswith("."):
                    continue
                try:
                    if entry.is_dir(follow_symlinks=False):
                        subdirs.append(Path(entry.path))
                except OSError:
                    continue
    except OSError as exc:
        list_error = f"Could not list this folder: {exc.strerror or exc}"
    subdirs.sort(key=lambda path: path.name.casefold())
    return _BrowseData(
        current=current,
        browse_error=browse_error,
        subdirs=tuple(subdirs),
        list_error=list_error,
    )


def _resolve_existing_folder(raw: str) -> tuple[Path | None, str | None]:
    candidate = Path(raw).expanduser()
    try:
        resolved = candidate.resolve(strict=True)
    except (OSError, RuntimeError):
        return None, f"Folder not found: {raw}"
    if not resolved.is_dir():
        return None, "That path is not a folder."
    return resolved, None


def _load_recent_libraries(
    manager: LibraryManager,
) -> tuple[list[RegistryEntry], str | None]:
    try:
        return manager.list_libraries(), None
    except WaveTwinError as exc:
        return [], str(exc)


def _open_library_for_scan(manager: LibraryManager, raw_path: str) -> tuple[str | None, str | None]:
    try:
        service, is_new = manager.open_library(Path(raw_path).expanduser())
        if is_new:
            service.start_scan()
        return service.library_id, None
    except WaveTwinError as exc:
        return None, str(exc)


async def _render_home(manager: LibraryManager, browse: str | None) -> None:
    entries, recent_error = await run.io_bound(_load_recent_libraries, manager)
    browse_data = await run.io_bound(_resolve_browse_dir, browse)
    root = _page_column()
    with root:
        _header(
            "Wave Twin",
            "Find duplicate audio files by sound, compare copies, and move extra "
            "copies to a quarantine folder you can restore from.",
        )
        ui.label("Recent libraries").classes("text-lg font-medium")
        recent_area = ui.column().classes("w-full gap-2")

        def draw_recent(items: list[RegistryEntry], error: str | None) -> None:
            recent_area.clear()
            with recent_area:
                if error is not None:
                    _message_card("Could not load recent libraries", error)
                    return
                if not items:
                    ui.label("No libraries yet. Choose a folder below to scan it.").classes(
                        "text-sm text-gray-600"
                    )
                    return
                for entry in items:
                    with (
                        ui.card().classes("w-full"),
                        ui.row().classes("w-full items-center justify-between gap-3 flex-wrap"),
                    ):
                        with ui.column().classes("gap-0 min-w-[220px] flex-1"):
                            ui.label(Path(entry.root).name or entry.root).classes(
                                "font-medium break-words"
                            )
                            ui.label(entry.root).classes("text-xs text-gray-600 break-words")
                            ui.label(
                                f"{entry.track_count} audio files · "
                                f"{entry.group_count} duplicate groups · "
                                f"Last scan: {format_timestamp(entry.last_scan_at)}"
                            ).classes("text-sm text-gray-600")

                        pending_forget = {"value": False}

                        async def forget(
                            library_id: str = entry.id,
                            forget_button: Any = None,
                            pending_forget: dict[str, bool] = pending_forget,
                        ) -> None:
                            if pending_forget["value"]:
                                return
                            pending_forget["value"] = True
                            _set_busy(forget_button, True)
                            try:
                                await run.io_bound(manager.forget_library, library_id)
                            except WaveTwinError as exc:
                                _notify(str(exc), type="warning")
                                pending_forget["value"] = False
                                _set_busy(forget_button, False)
                                return
                            _notify(
                                "Removed from recent libraries. Files were not changed.",
                                type="info",
                            )
                            pending_forget["value"] = False
                            refreshed, refresh_error = await run.io_bound(
                                _load_recent_libraries, manager
                            )
                            if _ui_alive(recent_area):
                                draw_recent(refreshed, refresh_error)

                        with ui.row().classes("items-center gap-1 ml-auto"):
                            ui.button(
                                "Open",
                                on_click=lambda library_id=entry.id: ui.navigate.to(
                                    f"/libraries/{library_id}"
                                ),
                            ).props("unelevated")
                            forget_button = ui.button("Forget").props("flat")
                            forget_button.on_click(
                                lambda _event=None, library_id=entry.id, button=forget_button: (
                                    forget(library_id, button)
                                )
                            )

        draw_recent(entries, recent_error)
        _render_folder_chooser(manager, browse_data)


def _render_folder_chooser(manager: LibraryManager, browse_data: _BrowseData) -> None:
    current = browse_data.current
    default_dir = Path.home() if Path.home().is_dir() else Path("/")

    def go_to(path: Path) -> None:
        ui.navigate.to(f"/?browse={quote(str(path), safe='')}")

    with ui.card().classes("w-full"):
        ui.label("Scan a folder").classes("text-lg font-medium")
        ui.label(
            "Browse to a music folder on this computer, then scan it. Hidden "
            "folders and symbolic links are skipped."
        ).classes("text-sm text-gray-600")
        if browse_data.browse_error:
            ui.label(browse_data.browse_error).classes("text-sm text-orange-800 break-words")
        ui.label("Current folder").classes("text-xs text-gray-600")
        ui.label(str(current)).classes("text-sm break-words")
        with ui.row().classes("items-center gap-2 flex-wrap"):
            if current != current.parent:
                ui.button(
                    "Parent folder",
                    on_click=lambda: go_to(current.parent),
                ).props("flat")
            if current != default_dir:
                ui.button(
                    "Home folder",
                    on_click=lambda: go_to(default_dir),
                ).props("flat")
        path_input = ui.input(label="Folder path", value=str(current)).classes("w-full")
        pending_go = {"value": False}
        pending_scan = {"value": False}

        async def go_from_input() -> None:
            if pending_go["value"]:
                return
            pending_go["value"] = True
            go_button.set_enabled(False)
            try:
                raw = (path_input.value or "").strip()
                if not raw:
                    _notify("Enter a folder path.", type="warning")
                    return
                resolved, error = await run.io_bound(_resolve_existing_folder, raw)
                if error is not None or resolved is None:
                    _notify(error or "Folder not found.", type="warning")
                    return
                go_to(resolved)
            finally:
                pending_go["value"] = False
                if _ui_alive(go_button):
                    go_button.set_enabled(True)

        async def scan_current() -> None:
            if pending_scan["value"]:
                return
            raw = (path_input.value or "").strip()
            if not raw:
                _notify("Enter a folder path.", type="warning")
                return
            pending_scan["value"] = True
            scan_button.set_enabled(False)
            scan_button.props("loading")
            try:
                library_id, error = await run.io_bound(_open_library_for_scan, manager, raw)
            finally:
                pending_scan["value"] = False
                if _ui_alive(scan_button):
                    _set_busy(scan_button, False)
            if error is not None or library_id is None:
                _notify(error or "Could not open that folder.", type="warning")
                return
            ui.navigate.to(f"/libraries/{library_id}")

        with ui.row().classes("items-center gap-2 flex-wrap"):
            go_button = ui.button("Go", on_click=go_from_input).props("outline")
            scan_button = ui.button("Scan this folder", on_click=scan_current).props("unelevated")

        if browse_data.list_error:
            ui.label(browse_data.list_error).classes("text-sm text-orange-800 break-words")
        elif browse_data.subdirs:
            subdirs = browse_data.subdirs
            ui.label(f"Subfolders ({len(subdirs)})").classes("text-sm text-gray-600")
            limit = 24
            show_state = {"all": False}
            subdir_area = ui.column().classes("w-full gap-1")

            def draw_subdirs() -> None:
                subdir_area.clear()
                with subdir_area:
                    shown = subdirs if show_state["all"] else subdirs[:limit]
                    with ui.row().classes("w-full gap-1 flex-wrap"):
                        for subdir in shown:
                            ui.button(
                                subdir.name,
                                on_click=lambda path=subdir: go_to(path),
                            ).props("flat dense")
                    if len(subdirs) > len(shown):
                        ui.button(
                            f"Show all {len(subdirs)} folders",
                            on_click=lambda: show_all_subdirs(),
                        ).props("flat dense")
                        ui.label(
                            f"Showing the first {limit} folders. Use Show all or type a path "
                            "to open another folder directly."
                        ).classes("text-xs text-gray-600")

            def show_all_subdirs() -> None:
                show_state["all"] = True
                draw_subdirs()

            draw_subdirs()
        else:
            ui.label("No subfolders here.").classes("text-sm text-gray-600")


def _render_scan_progress(progress: ScanProgress) -> None:
    with ui.card().classes("w-full"):
        ui.label(_SCAN_PHASE_LABELS.get(progress.phase, "Scanning")).classes("font-medium")
        value = (
            min(max(progress.completed / progress.total, 0.0), 1.0) if progress.total > 0 else 0.0
        )
        ui.linear_progress(value=value, show_value=False).classes("w-full")
        if progress.phase == "fingerprinting" and progress.total > 0:
            ui.label(f"{progress.completed} of {progress.total} files").classes(
                "text-sm text-gray-600"
            )
        if progress.current_file:
            ui.label(f"Current file: {progress.current_file}").classes(
                "text-sm text-gray-600 break-words"
            )


def _progress_active(progress: ScanProgress, scanning: bool) -> bool:
    return scanning or progress.phase in ACTIVE_SCAN_PHASES


def _load_library_view(service: LibraryService) -> _LibraryViewData:
    reconcile_warnings: tuple[str, ...] = ()
    try:
        reconcile_warnings = service.reconcile_warnings()
        scanning = service.is_scanning()
        progress = service.scan_progress()
        if _progress_active(progress, scanning):
            return _LibraryViewData(
                scanning=scanning,
                progress=progress,
                analysis=None,
                failed=(),
                track_count=0,
                warnings=(),
                reconcile_warnings=reconcile_warnings,
                eligibility=None,
                error=None,
            )
        analysis = service.analysis()
        failed = tuple(service.failed_tracks())
        track_count = service.track_count()
        warnings = service.scan_warnings()
        eligibility = service.bulk_eligibility()
        return _LibraryViewData(
            scanning=False,
            progress=progress,
            analysis=analysis,
            failed=failed,
            track_count=track_count,
            warnings=warnings,
            reconcile_warnings=reconcile_warnings,
            eligibility=eligibility,
            error=None,
        )
    except WaveTwinError as exc:
        try:
            progress = service.scan_progress()
        except WaveTwinError:
            progress = ScanProgress(phase="failed", message=str(exc))
        return _LibraryViewData(
            scanning=False,
            progress=progress,
            analysis=None,
            failed=(),
            track_count=0,
            warnings=(),
            reconcile_warnings=reconcile_warnings,
            eligibility=None,
            error=str(exc),
        )


def _load_library_page_data(
    service: LibraryService, removed_batch_id: str | None
) -> _LibraryPageData:
    removed_count: int | None = None
    removal_exists = False
    if removed_batch_id:
        try:
            batch = service.get_trash_batch(removed_batch_id)
        except WaveTwinError:
            batch = None
        if batch is not None:
            removal_exists = True
            if batch.state == "quarantined":
                removed_count = len(batch.entries)
    return _LibraryPageData(
        view=_load_library_view(service),
        removed_count=removed_count,
        removal_exists=removal_exists,
    )


def _poll_library_state(service: LibraryService) -> tuple[ScanProgress, bool]:
    return service.scan_progress(), service.is_scanning()


def _render_library_body(service: LibraryService, data: _LibraryViewData) -> None:
    progress = data.progress
    if progress.phase == "failed":
        with ui.card().classes("w-full"):
            ui.label("The last scan failed").classes("text-lg font-medium")
            ui.label(progress.message or "Unknown error").classes(
                "text-sm text-orange-800 break-words"
            )
            ui.label(
                "Some library data may already have been updated before the failure. "
                "Fix the problem above, then choose Scan again."
            ).classes("text-sm text-gray-600")
    if data.error is not None:
        _message_card("Could not load library data", data.error)
        return
    analysis = data.analysis
    if analysis is None:
        return
    failed = list(data.failed)
    track_count = data.track_count
    warnings = data.warnings
    reclaimable = sum(group.reclaimable_bytes for group in analysis.groups)
    with ui.row().classes("w-full gap-3 flex-wrap"):
        _stat_card("Audio files", str(track_count))
        _stat_card("Duplicate groups", str(len(analysis.groups)))
        _stat_card("Reclaimable", format_size(reclaimable))
        _stat_card("Failed files", str(len(failed)))

    if failed:
        with ui.expansion(f"Files that could not be processed ({len(failed)})").classes("w-full"):
            for track in failed:
                with ui.column().classes("gap-0 py-1"):
                    ui.label(track.filename).classes("text-sm font-medium break-words")
                    ui.label(track.path).classes("text-xs text-gray-600 break-words")
                    ui.label(track.error or "Unknown error").classes(
                        "text-xs text-orange-800 break-words"
                    )
    if warnings:
        with ui.expansion(f"Folder warnings ({len(warnings)})").classes("w-full"):
            for warning in warnings:
                ui.label(warning).classes("text-sm break-words")
    if data.reconcile_warnings:
        with ui.expansion(f"Recovery warnings ({len(data.reconcile_warnings)})").classes("w-full"):
            for warning in data.reconcile_warnings:
                ui.label(warning).classes("text-sm break-words")

    if not analysis.groups:
        with ui.card().classes("w-full"):
            ui.label("No duplicate groups were found.").classes("font-medium")
            if track_count == 0:
                ui.label(
                    "No audio files are recorded yet. Scan again after adding music to this folder."
                ).classes("text-sm text-gray-600")
            elif failed:
                ui.label("Some files could not be processed. They are listed above.").classes(
                    "text-sm text-gray-600"
                )
        return

    eligibility = data.eligibility
    if eligibility is not None and eligibility.eligible:
        with ui.card().classes("w-full"):
            ui.label(
                f"{eligibility.eligible_group_count} groups can be reviewed for one-step "
                "removal with their recommended keepers."
            ).classes("text-sm text-gray-600")
            ui.button(
                f"Review recommended removals ({pluralize_files(eligibility.removal_count)})",
                on_click=lambda: ui.navigate.to(
                    f"/libraries/{service.library_id}/removals/recommended"
                ),
            ).props("unelevated")
    if eligibility is not None and eligibility.skipped:
        with ui.expansion(f"Skipped groups ({len(eligibility.skipped)})").classes("w-full"):
            for item in eligibility.skipped:
                ui.label(
                    f"{item.keeper.filename}: {item.reason or 'Not eligible for one-step removal.'}"
                ).classes("text-sm break-words")

    for group in analysis.groups:
        keeper = group.keeper()
        breakdown = quality_breakdown(keeper)
        title = keeper.title.strip() or keeper.filename
        with ui.card().classes("w-full"):
            with ui.row().classes("w-full items-start justify-between gap-2 flex-wrap"):
                with ui.column().classes("gap-0 min-w-0 flex-1"):
                    ui.label(title).classes("text-lg font-medium break-words")
                    tags = " · ".join(
                        part for part in (keeper.artist, keeper.album) if part.strip()
                    )
                    if tags:
                        ui.label(tags).classes("text-sm text-gray-600")
                ui.badge(f"{len(group.tracks)} copies").props("outline")
            with ui.row().classes("items-center gap-2 flex-wrap"):
                ui.badge("Recommended keeper", color="positive")
                ui.label(
                    f"{_format_kind(keeper)} · {format_bitrate(keeper.bitrate)} · "
                    f"{format_size(keeper.size)} · score {breakdown.total:.1f}"
                ).classes("text-sm text-gray-600")
            ui.label(f"Keeper file: {keeper.filename}").classes("text-sm break-words")
            ui.label(f"Reclaimable: {format_size(group.reclaimable_bytes)}").classes("text-sm")
            ui.button(
                "Compare & listen",
                on_click=lambda group_id=group.id: ui.navigate.to(
                    f"/libraries/{service.library_id}/groups/{group_id}"
                ),
            ).props("outline")


async def _render_library(
    manager: LibraryManager,
    library_id: str,
    *,
    removed: str | None,
    notice: str | None,
    notice_store: NoticeStore,
) -> None:
    service, service_error = await _load_service(manager, library_id)
    root = _page_column()
    with root:
        if service is None:
            _draw_service_error(service, service_error)
            return
        page_data = await run.io_bound(_load_library_page_data, service, removed)
        notice_message = notice_store.consume(notice, library_id)
        _header(
            Path(service.root).name or str(service.root),
            str(service.root),
            ("Home", "/"),
        )
        if page_data.removed_count is not None:
            with ui.card().classes("w-full"):
                ui.label(
                    f"Moved {pluralize_files(page_data.removed_count)} to quarantine."
                ).classes("font-medium")
                ui.button(
                    "Open Recently removed",
                    on_click=lambda: ui.navigate.to(f"/libraries/{library_id}/removed"),
                ).props("outline")
        if notice_message:
            with ui.card().classes("w-full"):
                ui.label(notice_message).classes("font-medium")

        state: dict[str, Any] = {
            "busy": False,
            "timer": None,
            "polling": False,
            "was_active": _progress_active(page_data.view.progress, page_data.view.scanning),
            "last_key": None,
        }
        scan_button: Any = None

        async def start_scan() -> None:
            if state["busy"]:
                return
            state["busy"] = True
            _set_busy(scan_button, True)
            try:
                await run.io_bound(service.start_scan)
            except WaveTwinError as exc:
                _notify(str(exc), type="info")
                state["busy"] = False
                scanning_now = await run.io_bound(service.is_scanning)
                if _ui_alive(scan_button):
                    _set_busy(scan_button, False)
                    scan_button.set_enabled(not scanning_now)
                return
            state["busy"] = False
            state["was_active"] = True
            state["last_key"] = None
            if _ui_alive(scan_button):
                scan_button.props(remove="loading")
                scan_button.set_enabled(False)
            body_area.clear()
            body_area.set_visibility(False)
            progress_card.set_visibility(True)
            _update_progress_widgets(ScanProgress(phase="discovering"), True)
            _ensure_timer()

        with ui.row().classes("w-full items-center gap-2 flex-wrap"):
            scan_button = ui.button("Scan again", on_click=start_scan).props("unelevated")
            ui.button(
                "False positives",
                on_click=lambda: ui.navigate.to(f"/libraries/{library_id}/false-positives"),
            ).props("flat")
            ui.button(
                "Recently removed",
                on_click=lambda: ui.navigate.to(f"/libraries/{library_id}/removed"),
            ).props("flat")

        progress_card = ui.card().classes("w-full")
        with progress_card:
            phase_label = ui.label("Scanning").classes("font-medium")
            progress_bar = ui.linear_progress(value=0.0, show_value=False).classes("w-full")
            count_label = ui.label("").classes("text-sm text-gray-600")
            current_label = ui.label("").classes("text-sm text-gray-600 break-words")
        body_area = ui.column().classes("w-full gap-4")

        def _update_progress_widgets(progress: ScanProgress, active: bool) -> None:
            if not _ui_alive(phase_label):
                return
            phase_label.set_text(
                _SCAN_PHASE_LABELS.get(progress.phase, "Scanning")
                if active
                else (
                    "Scanning"
                    if progress.phase == "idle"
                    else _SCAN_PHASE_LABELS.get(progress.phase, "Scanning")
                )
            )
            value = (
                min(max(progress.completed / progress.total, 0.0), 1.0)
                if progress.total > 0
                else 0.0
            )
            progress_bar.set_value(value)
            show_count = progress.phase == "fingerprinting" and progress.total > 0
            count_label.set_visibility(show_count)
            if show_count:
                count_label.set_text(f"{progress.completed} of {progress.total} files")
            current_label.set_visibility(bool(progress.current_file))
            if progress.current_file:
                current_label.set_text(f"Current file: {progress.current_file}")

        def draw_body(data: _LibraryViewData) -> None:
            if not _ui_alive(body_area):
                return
            body_area.clear()
            body_area.set_visibility(True)
            with body_area:
                _render_library_body(service, data)

        def stop_timer() -> None:
            timer = state["timer"]
            state["timer"] = None
            if timer is not None:
                with contextlib.suppress(Exception):
                    timer.active = False
                    timer.cancel()

        async def poll() -> None:
            if state["polling"]:
                return
            state["polling"] = True
            try:
                progress, scanning = await run.io_bound(_poll_library_state, service)
                active = _progress_active(progress, scanning)
                key = (
                    progress.phase,
                    progress.completed,
                    progress.total,
                    progress.current_file,
                    progress.message,
                    scanning,
                )
                if key == state["last_key"]:
                    if not active and not state["was_active"]:
                        stop_timer()
                    return
                state["last_key"] = key
                if active:
                    state["was_active"] = True
                    if _ui_alive(progress_card):
                        progress_card.set_visibility(True)
                    _update_progress_widgets(progress, True)
                    if _ui_alive(scan_button):
                        scan_button.set_enabled(False)
                    return
                if state["was_active"]:
                    state["was_active"] = False
                    if _ui_alive(progress_card):
                        progress_card.set_visibility(False)
                    stop_timer()
                    data = await run.io_bound(_load_library_view, service)
                    draw_body(data)
                    if _ui_alive(scan_button):
                        scan_button.props(remove="loading")
                        scan_button.set_enabled(True)
                else:
                    stop_timer()
            except Exception:
                log.debug("Scan polling failed", exc_info=True)
            finally:
                state["polling"] = False

        def _ensure_timer() -> None:
            if state["timer"] is not None:
                return
            state["timer"] = ui.timer(0.8, poll, immediate=False)

        initial_active = _progress_active(page_data.view.progress, page_data.view.scanning)
        if initial_active:
            _update_progress_widgets(page_data.view.progress, True)
            progress_card.set_visibility(True)
            body_area.set_visibility(False)
            scan_button.set_enabled(False)
            _ensure_timer()
        else:
            progress_card.set_visibility(False)
            _update_progress_widgets(page_data.view.progress, False)
            scan_button.set_enabled(True)
            draw_body(page_data.view)
            if state["was_active"]:
                state["was_active"] = False


async def _render_group(
    manager: LibraryManager,
    library_id: str,
    group_id: str,
    notice_store: NoticeStore,
) -> None:
    service, service_error = await _load_service(manager, library_id)
    root = _page_column()
    with root:
        if service is None:
            _draw_service_error(service, service_error)
            return
        _header(
            "Compare copies",
            str(service.root),
            ("Back to library", f"/libraries/{library_id}"),
        )
        try:
            analysis = await run.io_bound(service.analysis)
        except WaveTwinError as exc:
            _message_card("Could not load duplicate group", str(exc))
            return
        group = analysis.find_group(group_id)
        if group is None:
            with ui.card().classes("w-full"):
                ui.label("This duplicate group is no longer current").classes("text-lg font-medium")
                ui.label(
                    "The library may have been rescanned, or the group was marked as a "
                    "false positive or removed."
                ).classes("text-sm text-gray-600")
                ui.button(
                    "Back to library",
                    on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                ).props("unelevated")
            return

        with ui.card().classes("w-full"):
            ui.label("Why these files are grouped").classes("font-medium")
            ui.label(
                "Each file has an acoustic fingerprint. Files are grouped when their "
                "fingerprints are more than 80% similar and their durations differ by "
                "at most 3 seconds. Copies can also be linked through other copies, so "
                "check the pairs below."
            ).classes("text-sm text-gray-600")
            members = list(group.tracks)
            for first_index, first in enumerate(members):
                for second in members[first_index + 1 :]:
                    metrics = analysis.pair_for(first.id, second.id)
                    if metrics is None:
                        continue
                    if metrics.excluded:
                        status = "Marked as false positive (ignored)"
                    elif metrics.direct:
                        status = "Direct match"
                    else:
                        status = "Not a direct match"
                    ui.label(
                        f"{first.filename} vs {second.filename}: "
                        f"{metrics.ratio * 100:.1f}% similar, duration difference "
                        f"{metrics.duration_diff:.1f} s. {status}."
                    ).classes("text-sm break-words")

        recommended_id = group.recommended_keeper_id
        with ui.card().classes("w-full"):
            ui.label("Which copy do you want to keep?").classes("text-lg font-medium")
            ui.label(
                "The recommended copy has the highest quality score. You can choose another copy; "
                "every other copy must directly match the copy you keep."
            ).classes("text-sm text-gray-600")
            initial_removals, initial_reason = keeper_removal_members(
                analysis, group, recommended_id
            )
            hint = ui.label(initial_reason or "").classes("text-sm text-orange-800")
            hint.set_visibility(bool(initial_reason))
            options = {
                track.id: _keeper_option_label(service.root, track, track.id == recommended_id)
                for track in group.tracks
            }
            feedback = ui.label("").classes("text-sm text-orange-800")
            feedback.set_visibility(False)
            radio = ui.radio(options, value=recommended_id).classes("w-full")
            with ui.row().classes("w-full items-center gap-2 flex-wrap"):
                review_button = ui.button("Review removal of other copies").props("unelevated")
                mark_button = ui.button("Mark as false positive").props("flat")
            busy = {"value": False}

            def selected_keeper_id() -> int:
                value = radio.value
                try:
                    return int(value)
                except (TypeError, ValueError):
                    return recommended_id

            def update_selection() -> None:
                removals, reason = keeper_removal_members(analysis, group, selected_keeper_id())
                hint.set_text(reason or "")
                hint.set_visibility(bool(reason))
                if not busy["value"]:
                    review_button.set_enabled(removals is not None and reason is None)
                feedback.set_visibility(False)

            async def review_removal() -> None:
                if busy["value"]:
                    return
                busy["value"] = True
                _set_busy(review_button, True)
                if _ui_alive(mark_button):
                    mark_button.set_enabled(False)
                try:
                    plan = await run.io_bound(
                        service.create_group_plan, group_id, selected_keeper_id()
                    )
                except WaveTwinError as exc:
                    if not _ui_alive(feedback):
                        return
                    busy["value"] = False
                    update_selection()
                    feedback.set_text(str(exc))
                    feedback.set_visibility(True)
                    if _ui_alive(mark_button):
                        mark_button.set_enabled(True)
                    _notify(str(exc), type="warning")
                    return
                _navigate(f"/libraries/{library_id}/removals/{quote(plan.token, safe='')}")

            async def mark_false_positive() -> None:
                if busy["value"]:
                    return
                busy["value"] = True
                _set_busy(mark_button, True)
                if _ui_alive(review_button):
                    review_button.set_enabled(False)
                try:
                    await run.io_bound(service.mark_group_false_positive, group_id)
                except WaveTwinError as exc:
                    if not _ui_alive(feedback):
                        return
                    busy["value"] = False
                    _set_busy(mark_button, False)
                    update_selection()
                    if _ui_alive(review_button):
                        review_button.set_enabled(False)
                    feedback.set_text(str(exc))
                    feedback.set_visibility(True)
                    _notify(str(exc), type="warning")
                    return
                token = notice_store.issue(
                    library_id,
                    "Marked as false positive. The files were not changed, and this "
                    "group will be ignored in future scans.",
                )
                _navigate(f"/libraries/{library_id}?notice={quote(token, safe='')}")

            radio.on_value_change(lambda _event: update_selection())
            review_button.on_click(review_removal)
            mark_button.on_click(mark_false_positive)
            review_button.set_enabled(initial_removals is not None and initial_reason is None)
            ui.label(
                "Not actually duplicates? Marking as a false positive leaves every file "
                "untouched and ignores this group in future scans."
            ).classes("text-sm text-gray-600")

        for track in group.tracks:
            is_recommended = track.id == recommended_id
            breakdown = quality_breakdown(track)
            with ui.card().classes("w-full"):
                with ui.row().classes("w-full items-start justify-between gap-2 flex-wrap"):
                    with ui.column().classes("gap-0 min-w-0 flex-1"):
                        ui.label(track.filename).classes("text-lg font-medium break-words")
                        ui.label(_relative_folder(service.root, track.path)).classes(
                            "text-xs text-gray-600 break-words"
                        )
                    if is_recommended:
                        ui.badge("Recommended", color="positive")
                tags = [
                    f"{label}: {value}"
                    for label, value in (
                        ("Title", track.title),
                        ("Artist", track.artist),
                        ("Album", track.album),
                    )
                    if value.strip()
                ]
                if tags:
                    ui.label(" · ".join(tags)).classes("text-sm break-words")
                else:
                    ui.label("No title, artist or album tags.").classes("text-sm text-gray-600")
                metadata_rows = [
                    {"field": "Format", "value": _format_kind(track)},
                    {"field": "Codec", "value": track.codec or "Unknown"},
                    {"field": "Bitrate", "value": format_bitrate(track.bitrate)},
                    {
                        "field": "Sample rate",
                        "value": format_sample_rate(track.sample_rate),
                    },
                    {"field": "Size", "value": format_size(track.size)},
                    {"field": "Duration", "value": format_duration(track.duration)},
                ]
                _two_column_table(
                    "Field",
                    "Value",
                    metadata_rows,
                    first_key="field",
                    second_key="value",
                )
                score_rows = [
                    {
                        "component": component.label,
                        "points": f"+{format_points(component.points)}",
                    }
                    for component in breakdown.components
                ]
                score_rows.append({"component": "Total score", "points": f"{breakdown.total:.1f}"})
                _two_column_table(
                    "Quality component",
                    "Points",
                    score_rows,
                    first_key="component",
                    second_key="points",
                )
                ui.audio(src=f"/libraries/{library_id}/tracks/{track.id}/audio").classes("w-full")


def _render_plan_summary(service: LibraryService, plan: RemovalPlan) -> None:
    if plan.bulk:
        ui.label(
            "Recommended keepers were selected automatically for each eligible group."
        ).classes("text-sm text-gray-600")
    for index, plan_group in enumerate(plan.groups, start=1):
        with ui.card().classes("w-full"):
            if len(plan.groups) > 1:
                ui.label(f"Group {index}").classes("text-xs text-gray-600")
            ui.label("Keep").classes("text-xs text-gray-600")
            ui.label(plan_group.keeper_filename).classes("font-medium break-words")
            ui.label(f"{plan_group.keeper_path} · {format_size(plan_group.keeper_size)}").classes(
                "text-sm text-gray-600 break-words"
            )
            ui.separator()
            ui.label(f"Move to quarantine ({pluralize_files(len(plan_group.removals))})").classes(
                "text-sm font-medium"
            )
            for snapshot in plan_group.removals:
                ui.label(f"{snapshot.path} · {format_size(snapshot.size)}").classes(
                    "text-sm break-words"
                )
    with ui.card().classes("w-full"):
        ui.label(f"Total to move: {format_size(plan.total_bytes)}").classes("font-medium")
        trash_root = Path(service.root) / ".wavetwin" / "trash"
        ui.label(f"Quarantine location: {trash_root}").classes("text-sm break-words")
        ui.label(
            "Nothing is permanently deleted. You can restore these files from Recently removed."
        ).classes("text-sm text-gray-600")


def _render_review_unavailable(library_id: str, message: str) -> None:
    with ui.card().classes("w-full"):
        ui.label("Review unavailable").classes("text-lg font-medium")
        ui.label(message).classes("text-sm break-words")
        ui.label("Return to the library to create a new removal review.").classes(
            "text-sm text-gray-600"
        )
        ui.button(
            "Back to library",
            on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
        ).props("unelevated")


def _draw_review_page(
    service: LibraryService,
    library_id: str,
    token: str,
    plan: RemovalPlan,
    eligibility: BulkEligibility | None = None,
) -> None:
    root = _page_column()
    with root:
        _header(
            "Review removal",
            str(service.root),
            ("Back to library", f"/libraries/{library_id}"),
        )
        review_area = ui.column().classes("w-full gap-4")

        def draw_failure(message: str) -> None:
            if not _ui_alive(review_area):
                return
            review_area.clear()
            with review_area, ui.card().classes("w-full"):
                ui.label("Could not remove files").classes("text-lg font-medium")
                ui.label(message).classes("text-sm break-words")
                ui.button(
                    "Back to library",
                    on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                ).props("unelevated")

        def draw_review() -> None:
            review_area.clear()
            with review_area:
                _render_plan_summary(service, plan)
                if eligibility is not None and eligibility.skipped:
                    with ui.expansion(f"Skipped groups ({len(eligibility.skipped)})").classes(
                        "w-full"
                    ):
                        for item in eligibility.skipped:
                            ui.label(
                                f"{item.keeper.filename}: "
                                f"{item.reason or 'Not eligible for one-step removal.'}"
                            ).classes("text-sm break-words")
                phrase_input = ui.input(label=f'Type "{plan.phrase}" to confirm').classes("w-full")
                ui.label(f"Type exactly: {plan.phrase}").classes("text-sm text-gray-600")
                pending = {"value": False}

                async def confirm() -> None:
                    if pending["value"]:
                        return
                    pending["value"] = True
                    _set_busy(confirm_button, True)
                    phrase = phrase_input.value or ""
                    try:
                        result = await run.io_bound(service.confirm_plan, token, phrase)
                    except WaveTwinError as exc:
                        draw_failure(str(exc))
                        return
                    _navigate(f"/libraries/{library_id}?removed={quote(result.batch_id, safe='')}")

                with ui.row().classes("w-full items-center gap-2 flex-wrap"):
                    confirm_button = ui.button(
                        _move_button_label(plan.removal_count), on_click=confirm
                    ).props("unelevated")
                    ui.button(
                        "Cancel",
                        on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                    ).props("flat")

        draw_review()


async def _render_review_screen(
    manager: LibraryManager,
    library_id: str,
    token: str,
    *,
    plan: RemovalPlan | None = None,
) -> None:
    service, service_error = await _load_service(manager, library_id)
    if service is None:
        root = _page_column()
        with root:
            _draw_service_error(service, service_error)
        return
    if plan is None:
        try:
            plan = await run.io_bound(service.get_active_plan, token)
        except WaveTwinError as exc:
            root = _page_column()
            with root:
                _header(
                    "Review removal",
                    str(service.root),
                    ("Back to library", f"/libraries/{library_id}"),
                )
                _render_review_unavailable(library_id, str(exc))
            return
    _draw_review_page(service, library_id, token, plan)


async def _render_bulk_review(
    manager: LibraryManager,
    library_id: str,
    notice_store: NoticeStore,
) -> None:
    del notice_store
    service, service_error = await _load_service(manager, library_id)
    if service is None:
        root = _page_column()
        with root:
            _draw_service_error(service, service_error)
        return
    try:
        plan = await run.io_bound(service.get_or_create_bulk_plan)
    except WaveTwinError as exc:
        root = _page_column()
        with root:
            _header(
                "Review removal",
                str(service.root),
                ("Back to library", f"/libraries/{library_id}"),
            )
            _render_review_unavailable(library_id, str(exc))
        return
    try:
        eligibility = await run.io_bound(service.bulk_eligibility)
    except WaveTwinError:
        eligibility = None
    _draw_review_page(service, library_id, plan.token, plan, eligibility)


def _load_false_positive_pairs(
    service: LibraryService,
) -> tuple[list[Any], str | None]:
    try:
        return service.list_false_positives(), None
    except WaveTwinError as exc:
        return [], str(exc)


async def _render_false_positives(manager: LibraryManager, library_id: str) -> None:
    service, service_error = await _load_service(manager, library_id)
    root = _page_column()
    with root:
        if service is None:
            _draw_service_error(service, service_error)
            return
        pairs, pairs_error = await run.io_bound(_load_false_positive_pairs, service)
        _header(
            "False positives",
            str(service.root),
            ("Back to library", f"/libraries/{library_id}"),
        )
        ui.label(
            "Marked pairs are ignored when duplicates are detected. "
            "The files themselves are never changed."
        ).classes("text-sm text-gray-600")
        list_area = ui.column().classes("w-full gap-3")

        def draw_list(pairs_to_draw: list[Any], error: str | None) -> None:
            if not _ui_alive(list_area):
                return
            list_area.clear()
            with list_area:
                if error is not None:
                    _message_card("Could not load false positives", error)
                    return
                if not pairs_to_draw:
                    with ui.card().classes("w-full"):
                        ui.label("No false positives are marked.").classes("font-medium")
                        ui.button(
                            "Back to library",
                            on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                        ).props("outline")
                    return
                for pair in pairs_to_draw:
                    with ui.card().classes("w-full"):
                        ui.label(f"{pair.first.filename} and {pair.second.filename}").classes(
                            "font-medium break-words"
                        )
                        ui.label(pair.first.path).classes("text-xs text-gray-600 break-words")
                        ui.label(pair.second.path).classes("text-xs text-gray-600 break-words")
                        ui.label(
                            f"Similarity: {pair.similarity * 100:.1f}% · "
                            f"Duration difference: {pair.duration_diff:.1f} s · "
                            f"Marked: {format_timestamp(pair.created_at)}"
                        ).classes("text-sm text-gray-600")
                        pending = {"value": False}

                        async def reenable(
                            first_id: int = pair.first.id,
                            second_id: int = pair.second.id,
                            button: Any = None,
                            pending: dict[str, bool] = pending,
                        ) -> None:
                            if pending["value"]:
                                return
                            pending["value"] = True
                            _set_busy(button, True)
                            try:
                                removed = await run.io_bound(
                                    service.unmark_false_positive, first_id, second_id
                                )
                            except WaveTwinError as exc:
                                _notify(str(exc), type="warning")
                                pending["value"] = False
                                _set_busy(button, False)
                                return
                            if removed:
                                _notify(
                                    "These files can be detected as duplicates again.",
                                    type="positive",
                                )
                            else:
                                _notify("That pair is no longer marked.", type="info")
                            refreshed, refresh_error = await run.io_bound(
                                _load_false_positive_pairs, service
                            )
                            pending["value"] = False
                            draw_list(refreshed, refresh_error)

                        reenable_button = ui.button("Detect as duplicates again").props("outline")
                        reenable_button.on_click(
                            _async_click_handler(
                                reenable,
                                pair.first.id,
                                pair.second.id,
                                reenable_button,
                                pending,
                            )
                        )

        draw_list(pairs, pairs_error)


def _load_batches(service: LibraryService) -> tuple[list[Any], str | None]:
    try:
        return service.list_trash_batches(), None
    except WaveTwinError as exc:
        return [], str(exc)


async def _render_removed(manager: LibraryManager, library_id: str) -> None:
    service, service_error = await _load_service(manager, library_id)
    root = _page_column()
    with root:
        if service is None:
            _draw_service_error(service, service_error)
            return
        batches, batches_error = await run.io_bound(_load_batches, service)
        _header(
            "Recently removed",
            str(service.root),
            ("Back to library", f"/libraries/{library_id}"),
        )
        ui.label(
            "Moved files stay in the quarantine folder inside the library. Wave Twin "
            "never permanently deletes files. Empty the quarantine folder yourself if "
            "you no longer need those files."
        ).classes("text-sm text-gray-600")
        error_area = ui.column().classes("w-full")
        list_area = ui.column().classes("w-full gap-3")
        pending_batches: set[str] = set()

        def draw_list(batches_to_draw: list[Any], error: str | None) -> None:
            if not _ui_alive(list_area):
                return
            list_area.clear()
            with list_area:
                if error is not None:
                    _message_card("Could not load quarantine batches", error)
                    return
                if not batches_to_draw:
                    with ui.card().classes("w-full"):
                        ui.label("No files have been moved to quarantine yet.").classes(
                            "font-medium"
                        )
                        ui.button(
                            "Back to library",
                            on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                        ).props("outline")
                    return
                for batch in batches_to_draw:
                    quarantined = batch.state == "quarantined"
                    state_text = "In quarantine" if quarantined else "Restored"
                    with ui.card().classes("w-full"):
                        with ui.row().classes("w-full items-start justify-between gap-2 flex-wrap"):
                            with ui.column().classes("gap-0 min-w-0 flex-1"):
                                ui.label(f"Batch {batch.batch_id}").classes(
                                    "font-medium break-words"
                                )
                                ui.label(
                                    f"{format_timestamp(batch.created_at)} · "
                                    f"{format_size(batch.total_bytes)} · "
                                    f"{pluralize_files(len(batch.entries))}"
                                ).classes("text-sm text-gray-600")
                                if batch.keeper_summary:
                                    ui.label(f"Kept: {batch.keeper_summary}").classes(
                                        "text-sm text-gray-600 break-words"
                                    )
                            ui.badge(
                                state_text,
                                color="warning" if quarantined else "positive",
                            ).props("outline")
                        for entry in batch.entries:
                            ui.label(f"{entry.original_path} · {format_size(entry.size)}").classes(
                                "text-sm break-words"
                            )
                        if quarantined:

                            async def restore(
                                batch_id: str = batch.batch_id,
                                restore_button: Any = None,
                            ) -> None:
                                if batch_id in pending_batches:
                                    return
                                pending_batches.add(batch_id)
                                _set_busy(restore_button, True)
                                succeeded = False
                                try:
                                    result = await run.io_bound(service.restore_batch, batch_id)
                                except RestoreConflictError as exc:
                                    if _ui_alive(error_area):
                                        error_area.clear()
                                        with error_area:
                                            _error_card(
                                                "Could not restore this batch",
                                                str(exc),
                                                list(exc.conflicts),
                                            )
                                    _notify(str(exc), type="warning")
                                except RestoreError as exc:
                                    if _ui_alive(error_area):
                                        error_area.clear()
                                        with error_area:
                                            _error_card(
                                                "Could not restore this batch",
                                                str(exc),
                                                list(exc.rollback_errors),
                                            )
                                    _notify(str(exc), type="warning")
                                except WaveTwinError as exc:
                                    if _ui_alive(error_area):
                                        error_area.clear()
                                        with error_area:
                                            _error_card("Could not restore this batch", str(exc))
                                    _notify(str(exc), type="warning")
                                else:
                                    succeeded = True
                                    if _ui_alive(error_area):
                                        error_area.clear()
                                    _notify(
                                        f"Restored {pluralize_files(result.restored_count)} "
                                        "to the original locations.",
                                        type="positive",
                                    )
                                if not succeeded:
                                    pending_batches.discard(batch_id)
                                refreshed, refresh_error = await run.io_bound(
                                    _load_batches, service
                                )
                                draw_list(refreshed, refresh_error)

                            restore_button = ui.button(
                                f"Restore {pluralize_files(len(batch.entries))}",
                            ).props("outline")
                            restore_button.on_click(
                                _async_click_handler(restore, batch.batch_id, restore_button)
                            )
                        elif batch.restored_at:
                            ui.label(f"Restored {format_timestamp(batch.restored_at)}").classes(
                                "text-sm text-gray-600"
                            )

        draw_list(batches, batches_error)


def register_web(
    manager: LibraryManager,
    access_key: str | None,
    session_secret: bytes,
) -> None:
    """Register auth middleware, HTTP routes and NiceGUI pages once."""
    sessions = SessionStore(max_age=COOKIE_MAX_AGE)
    notice_store = NoticeStore()
    app.add_middleware(
        AuthMiddleware,
        access_key=access_key,
        session_secret=session_secret,
        sessions=sessions,
    )

    @app.get("/healthz")
    async def healthz() -> dict[str, str]:
        return {"status": "ok"}

    @app.get("/login", response_class=HTMLResponse)
    async def login_page(request: Request, next: str | None = None) -> Response:
        if access_key is None:
            return RedirectResponse("/", status_code=303)
        target = sanitize_next(next)
        if has_valid_session(request.headers.get("cookie"), sessions):
            return RedirectResponse(target, status_code=303)
        return HTMLResponse(render_login_page(next_path=target))

    @app.post("/login")
    async def login_submit(request: Request, next: str | None = None) -> Response:
        if access_key is None:
            return RedirectResponse("/", status_code=303)
        try:
            form = await request.form()
        except Exception:
            form = {}
        raw_key = form.get("key")
        candidate = raw_key if isinstance(raw_key, str) else ""
        raw_next = form.get("next")
        if isinstance(raw_next, str):
            target_input = raw_next
        elif next is not None:
            target_input = next
        else:
            target_input = "/"
        target = sanitize_next(target_input)
        if keys_match(candidate, access_key):
            token = sessions.create()
            response = RedirectResponse(target, status_code=303)
            response.headers.append(
                "set-cookie",
                build_session_cookie(
                    token,
                    secure=is_https_request(request),
                ),
            )
            return response
        return HTMLResponse(
            render_login_page(
                next_path=target,
                error="That key is not correct. Check the terminal output and try again.",
            ),
            status_code=401,
        )

    @app.get("/logout")
    async def logout(request: Request) -> Response:
        token = cookie_value(request.headers.get("cookie"))
        sessions.revoke(token)
        response = RedirectResponse("/login" if access_key is not None else "/", status_code=303)
        response.headers.append(
            "set-cookie",
            build_session_cookie(
                "",
                clear=True,
                secure=is_https_request(request),
            ),
        )
        return response

    @app.api_route("/libraries/{library_id}/tracks/{track_id}/audio", methods=["GET", "HEAD"])
    async def track_audio(library_id: str, track_id: int) -> Response:
        try:
            service = await run.io_bound(manager.get_library, library_id)
        except PathSafetyError:
            return JSONResponse({"detail": "Audio file cannot be served."}, status_code=403)
        except WaveTwinError:
            return JSONResponse({"detail": "Library registry could not be read."}, status_code=503)
        if service is None:
            return JSONResponse({"detail": "Library not found."}, status_code=404)
        try:
            path = await run.io_bound(service.audio_file_for, track_id)
        except TrackNotFound:
            return JSONResponse({"detail": "Audio file not found."}, status_code=404)
        except FileMissingError:
            return JSONResponse({"detail": "Audio file is missing."}, status_code=404)
        except PathSafetyError:
            return JSONResponse({"detail": "Audio file cannot be served."}, status_code=403)
        except WaveTwinError:
            return JSONResponse({"detail": "Audio file not found."}, status_code=404)
        return FileResponse(
            path,
            media_type=media_type_for_audio(path),
            headers={"Cache-Control": "no-store"},
        )

    @ui.page("/", title="Wave Twin", response_timeout=30.0)
    async def home_page(browse: str | None = None) -> None:
        await _render_home(manager, browse)

    @ui.page("/libraries/{library_id}", title="Wave Twin", response_timeout=30.0)
    async def library_page(
        library_id: str,
        removed: str | None = None,
        marked: str | None = None,
        notice: str | None = None,
    ) -> None:
        del marked
        await _render_library(
            manager,
            library_id,
            removed=removed,
            notice=notice,
            notice_store=notice_store,
        )

    @ui.page("/libraries/{library_id}/groups/{group_id}", title="Wave Twin", response_timeout=30.0)
    async def group_page(library_id: str, group_id: str) -> None:
        await _render_group(manager, library_id, group_id, notice_store)

    @ui.page("/libraries/{library_id}/false-positives", title="Wave Twin", response_timeout=30.0)
    async def false_positives_page(library_id: str) -> None:
        await _render_false_positives(manager, library_id)

    @ui.page("/libraries/{library_id}/removed", title="Wave Twin", response_timeout=30.0)
    async def removed_page(library_id: str) -> None:
        await _render_removed(manager, library_id)

    @ui.page(
        "/libraries/{library_id}/removals/recommended",
        title="Wave Twin",
        response_timeout=30.0,
    )
    async def bulk_review_page(library_id: str) -> None:
        await _render_bulk_review(manager, library_id, notice_store)

    @ui.page("/libraries/{library_id}/removals/{token}", title="Wave Twin", response_timeout=30.0)
    async def review_page(library_id: str, token: str) -> None:
        await _render_review_screen(manager, library_id, token)
