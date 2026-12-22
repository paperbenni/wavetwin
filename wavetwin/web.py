"""NiceGUI web interface for Wave Twin.

Page functions render from the authoritative LibraryService on every request
and every event. The server validates all destructive actions; browser state
is never trusted. Registration happens once per server process via
register_web() before ui.run().
"""

from __future__ import annotations

import mimetypes
import os
from pathlib import Path
from typing import Any
from urllib.parse import quote

from fastapi import Request
from fastapi.responses import FileResponse, HTMLResponse, JSONResponse, RedirectResponse, Response
from nicegui import app, ui

from wavetwin.auth import (
    AuthMiddleware,
    build_session_cookie,
    has_valid_session,
    keys_match,
    render_login_page,
    sanitize_next,
)
from wavetwin.domain import (
    FileMissingError,
    PathSafetyError,
    RemovalPlan,
    RestoreConflictError,
    RestoreError,
    Track,
    TrackNotFound,
    WaveTwinError,
    bulk_eligible_groups,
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


def _open_service(manager: LibraryManager, library_id: str) -> LibraryService | None:
    try:
        service = manager.get_library(library_id)
    except WaveTwinError as exc:
        _message_card("Could not open library", str(exc))
        return None
    if service is None:
        _missing_library()
        return None
    return service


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


def _resolve_browse_dir(
    browse: str | None,
) -> tuple[Path, str | None, list[Path], str | None]:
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
    return current, browse_error, subdirs, list_error


def _render_home(manager: LibraryManager, browse: str | None) -> None:
    root = _page_column()
    with root:
        _header(
            "Wave Twin",
            "Find duplicate audio files by sound, compare copies, and move extra "
            "copies to a quarantine folder you can restore from.",
        )
        ui.label("Recent libraries").classes("text-lg font-medium")
        recent_area = ui.column().classes("w-full gap-2")

        def draw_recent() -> None:
            recent_area.clear()
            with recent_area:
                try:
                    entries = manager.list_libraries()
                except WaveTwinError as exc:
                    _message_card("Could not load recent libraries", str(exc))
                    return
                if not entries:
                    ui.label("No libraries yet. Choose a folder below to scan it.").classes(
                        "text-sm text-gray-600"
                    )
                    return
                for entry in entries:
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

                        def forget(library_id: str = entry.id) -> None:
                            try:
                                manager.forget_library(library_id)
                            except WaveTwinError as exc:
                                ui.notify(str(exc), type="warning")
                            else:
                                ui.notify(
                                    "Removed from recent libraries. Files were not changed.",
                                    type="info",
                                )
                                draw_recent()

                        with ui.row().classes("items-center gap-1 ml-auto"):
                            ui.button(
                                "Open",
                                on_click=lambda library_id=entry.id: ui.navigate.to(
                                    f"/libraries/{library_id}"
                                ),
                            ).props("unelevated")
                            ui.button("Forget", on_click=forget).props("flat")

        draw_recent()
        _render_folder_chooser(manager, browse)


def _render_folder_chooser(manager: LibraryManager, browse: str | None) -> None:
    current, browse_error, subdirs, list_error = _resolve_browse_dir(browse)
    default_dir = Path.home() if Path.home().is_dir() else Path("/")

    def go_to(path: Path) -> None:
        ui.navigate.to(f"/?browse={quote(str(path), safe='')}")

    with ui.card().classes("w-full"):
        ui.label("Scan a folder").classes("text-lg font-medium")
        ui.label(
            "Browse to a music folder on this computer, then scan it. Hidden "
            "folders and symbolic links are skipped."
        ).classes("text-sm text-gray-600")
        if browse_error:
            ui.label(browse_error).classes("text-sm text-orange-800 break-words")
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

        def go_from_input() -> None:
            raw = (path_input.value or "").strip()
            if not raw:
                ui.notify("Enter a folder path.", type="warning")
                return
            candidate = Path(raw).expanduser()
            try:
                resolved = candidate.resolve(strict=True)
            except (OSError, RuntimeError):
                ui.notify(f"Folder not found: {raw}", type="warning")
                return
            if not resolved.is_dir():
                ui.notify("That path is not a folder.", type="warning")
                return
            go_to(resolved)

        def scan_current() -> None:
            try:
                service, is_new = manager.open_library(current)
            except WaveTwinError as exc:
                ui.notify(str(exc), type="warning")
                return
            if is_new:
                try:
                    service.start_scan()
                except WaveTwinError as exc:
                    ui.notify(str(exc), type="warning")
                    return
            ui.navigate.to(f"/libraries/{service.library_id}")

        with ui.row().classes("items-center gap-2 flex-wrap"):
            ui.button("Go", on_click=go_from_input).props("outline")
            ui.button("Scan this folder", on_click=scan_current).props("unelevated")

        if list_error:
            ui.label(list_error).classes("text-sm text-orange-800 break-words")
        elif subdirs:
            ui.label(f"Subfolders ({len(subdirs)})").classes("text-sm text-gray-600")
            shown = subdirs[:60]
            with ui.row().classes("w-full gap-1 flex-wrap"):
                for subdir in shown:
                    ui.button(
                        subdir.name,
                        on_click=lambda path=subdir: go_to(path),
                    ).props("flat dense")
            if len(subdirs) > len(shown):
                ui.label(
                    f"Showing the first {len(shown)} folders. "
                    "Type a path to open another folder directly."
                ).classes("text-xs text-gray-600")
        else:
            ui.label("No subfolders here.").classes("text-sm text-gray-600")


def _render_scan_progress(progress: ScanProgress) -> None:
    phase_labels = {
        "discovering": "Discovering audio files",
        "fingerprinting": "Fingerprinting audio files",
        "analyzing": "Analyzing duplicates",
    }
    with ui.card().classes("w-full"):
        ui.label(phase_labels.get(progress.phase, "Scanning")).classes("font-medium")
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


def _render_library(
    manager: LibraryManager,
    library_id: str,
    *,
    removed: str | None,
    count: str | None,
    marked: str | None,
) -> None:
    root = _page_column()
    with root:
        service = _open_service(manager, library_id)
        if service is None:
            return
        _header(
            Path(service.root).name or str(service.root),
            str(service.root),
            ("Home", "/"),
        )
        if removed is not None:
            try:
                removed_count = max(0, int(count or "0"))
            except ValueError:
                removed_count = 0
            with ui.card().classes("w-full"):
                ui.label(f"Moved {pluralize_files(removed_count)} to quarantine.").classes(
                    "font-medium"
                )
                ui.button(
                    "Open Recently removed",
                    on_click=lambda: ui.navigate.to(f"/libraries/{library_id}/removed"),
                ).props("outline")
        if marked == "1":
            with ui.card().classes("w-full"):
                ui.label(
                    "Marked as false positive. The files were not changed, and this "
                    "group will be ignored in future scans."
                ).classes("font-medium")
        state = {"was_active": service.is_scanning()}

        def start_scan() -> None:
            try:
                service.start_scan()
            except WaveTwinError as exc:
                ui.notify(str(exc), type="info")
                return
            state["was_active"] = True
            draw_body()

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

        body_area = ui.column().classes("w-full gap-4")

        def draw_body() -> None:
            scanning = service.is_scanning()
            scan_button.set_enabled(not scanning)
            body_area.clear()
            with body_area:
                _render_library_body(service)

        draw_body()

        def poll() -> None:
            scanning = service.is_scanning()
            if scanning:
                state["was_active"] = True
                draw_body()
            elif state["was_active"]:
                state["was_active"] = False
                draw_body()

        ui.timer(0.8, poll)


def _render_library_body(service: LibraryService) -> None:
    progress = service.scan_progress()
    scanning = service.is_scanning()
    if scanning or progress.phase in ACTIVE_SCAN_PHASES:
        _render_scan_progress(progress)
        return
    if progress.phase == "failed":
        with ui.card().classes("w-full"):
            ui.label("The last scan failed").classes("text-lg font-medium")
            ui.label(progress.message or "Unknown error").classes(
                "text-sm text-orange-800 break-words"
            )
            ui.label(
                "Fix the problem above, then choose Scan again. Existing library data is unchanged."
            ).classes("text-sm text-gray-600")
    try:
        analysis = service.analysis()
        failed = service.failed_tracks()
        track_count = service.track_count()
        warnings = service.scan_warnings()
    except WaveTwinError as exc:
        _message_card("Could not load library data", str(exc))
        return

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

    eligible = bulk_eligible_groups(analysis)
    eligible_file_count = sum(len(group.tracks) - 1 for group, _keeper in eligible)
    if eligible:
        with ui.card().classes("w-full"):
            ui.label(
                f"{len(eligible)} groups can be reviewed for one-step removal "
                "with their recommended keepers."
            ).classes("text-sm text-gray-600")
            ui.button(
                f"Review recommended removals ({pluralize_files(eligible_file_count)})",
                on_click=lambda: ui.navigate.to(
                    f"/libraries/{service.library_id}/removals/recommended"
                ),
            ).props("unelevated")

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


def _render_group(manager: LibraryManager, library_id: str, group_id: str) -> None:
    root = _page_column()
    with root:
        service = _open_service(manager, library_id)
        if service is None:
            return
        _header(
            "Compare copies",
            str(service.root),
            ("Back to library", f"/libraries/{library_id}"),
        )
        try:
            analysis = service.analysis()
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
                review_button.set_enabled(removals is not None and reason is None)
                feedback.set_visibility(False)

            def review_removal() -> None:
                try:
                    plan = service.create_group_plan(group_id, selected_keeper_id())
                except WaveTwinError as exc:
                    feedback.set_text(str(exc))
                    feedback.set_visibility(True)
                    ui.notify(str(exc), type="warning")
                    return
                ui.navigate.to(f"/libraries/{library_id}/removals/{quote(plan.token, safe='')}")

            def mark_false_positive() -> None:
                try:
                    service.mark_group_false_positive(group_id)
                except WaveTwinError as exc:
                    feedback.set_text(str(exc))
                    feedback.set_visibility(True)
                    ui.notify(str(exc), type="warning")
                    return
                ui.navigate.to(f"/libraries/{library_id}?marked=1")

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


def _render_review_screen(
    manager: LibraryManager,
    library_id: str,
    token: str,
    *,
    plan: RemovalPlan | None = None,
) -> None:
    root = _page_column()
    with root:
        service = _open_service(manager, library_id)
        if service is None:
            return
        if plan is None:
            try:
                plan = service.get_active_plan(token)
            except WaveTwinError as exc:
                _render_review_unavailable(library_id, str(exc))
                return
        _header(
            "Review removal",
            str(service.root),
            ("Back to library", f"/libraries/{library_id}"),
        )
        review_area = ui.column().classes("w-full gap-4")

        def draw_failure(message: str) -> None:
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
                phrase_input = ui.input(label=f'Type "{plan.phrase}" to confirm').classes("w-full")
                ui.label(f"Type exactly: {plan.phrase}").classes("text-sm text-gray-600")

                def confirm() -> None:
                    try:
                        result = service.confirm_plan(token, phrase_input.value or "")
                    except WaveTwinError as exc:
                        draw_failure(str(exc))
                        return
                    ui.navigate.to(
                        f"/libraries/{library_id}?removed="
                        f"{quote(result.batch_id, safe='')}&count={result.moved_count}"
                    )

                with ui.row().classes("w-full items-center gap-2 flex-wrap"):
                    ui.button(_move_button_label(plan.removal_count), on_click=confirm).props(
                        "unelevated"
                    )
                    ui.button(
                        "Cancel",
                        on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                    ).props("flat")

        draw_review()


def _render_bulk_review(manager: LibraryManager, library_id: str) -> None:
    try:
        service = manager.get_library(library_id)
    except WaveTwinError as exc:
        root = _page_column()
        with root:
            _message_card("Could not open library", str(exc))
        return
    if service is None:
        root = _page_column()
        with root:
            _missing_library()
        return
    try:
        plan = service.create_bulk_plan()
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
    _render_review_screen(manager, library_id, plan.token, plan=plan)


def _render_false_positives(manager: LibraryManager, library_id: str) -> None:
    root = _page_column()
    with root:
        service = _open_service(manager, library_id)
        if service is None:
            return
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

        def draw_list() -> None:
            list_area.clear()
            with list_area:
                try:
                    pairs = service.list_false_positives()
                except WaveTwinError as exc:
                    _message_card("Could not load false positives", str(exc))
                    return
                if not pairs:
                    with ui.card().classes("w-full"):
                        ui.label("No false positives are marked.").classes("font-medium")
                        ui.button(
                            "Back to library",
                            on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                        ).props("outline")
                    return
                for pair in pairs:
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

                        def reenable(
                            first_id: int = pair.first.id,
                            second_id: int = pair.second.id,
                        ) -> None:
                            try:
                                removed = service.unmark_false_positive(first_id, second_id)
                            except WaveTwinError as exc:
                                ui.notify(str(exc), type="warning")
                            else:
                                if removed:
                                    ui.notify(
                                        "These files can be detected as duplicates again.",
                                        type="positive",
                                    )
                                else:
                                    ui.notify("That pair is no longer marked.", type="info")
                            draw_list()

                        ui.button("Detect as duplicates again", on_click=reenable).props("outline")

        draw_list()


def _render_removed(manager: LibraryManager, library_id: str) -> None:
    root = _page_column()
    with root:
        service = _open_service(manager, library_id)
        if service is None:
            return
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

        def draw_list() -> None:
            list_area.clear()
            with list_area:
                try:
                    batches = service.list_trash_batches()
                except WaveTwinError as exc:
                    _message_card("Could not load quarantine batches", str(exc))
                    return
                if not batches:
                    with ui.card().classes("w-full"):
                        ui.label("No files have been moved to quarantine yet.").classes(
                            "font-medium"
                        )
                        ui.button(
                            "Back to library",
                            on_click=lambda: ui.navigate.to(f"/libraries/{library_id}"),
                        ).props("outline")
                    return
                for batch in batches:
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

                            def restore(batch_id: str = batch.batch_id) -> None:
                                try:
                                    result = service.restore_batch(batch_id)
                                except RestoreConflictError as exc:
                                    error_area.clear()
                                    with error_area:
                                        _error_card(
                                            "Could not restore this batch",
                                            str(exc),
                                            list(exc.conflicts),
                                        )
                                    draw_list()
                                    return
                                except RestoreError as exc:
                                    error_area.clear()
                                    with error_area:
                                        _error_card(
                                            "Could not restore this batch",
                                            str(exc),
                                            list(exc.rollback_errors),
                                        )
                                    draw_list()
                                    return
                                except WaveTwinError as exc:
                                    error_area.clear()
                                    with error_area:
                                        _error_card("Could not restore this batch", str(exc))
                                    draw_list()
                                    return
                                error_area.clear()
                                ui.notify(
                                    f"Restored {pluralize_files(result.restored_count)} "
                                    "to the original locations.",
                                    type="positive",
                                )
                                draw_list()

                            ui.button(
                                f"Restore {pluralize_files(len(batch.entries))}",
                                on_click=restore,
                            ).props("outline")
                        elif batch.restored_at:
                            ui.label(f"Restored {format_timestamp(batch.restored_at)}").classes(
                                "text-sm text-gray-600"
                            )

        draw_list()


def register_web(
    manager: LibraryManager,
    access_key: str | None,
    session_secret: bytes,
) -> None:
    """Register auth middleware, HTTP routes and NiceGUI pages once."""
    app.add_middleware(AuthMiddleware, access_key=access_key, session_secret=session_secret)

    @app.get("/healthz")
    async def healthz() -> dict[str, str]:
        return {"status": "ok"}

    @app.get("/login", response_class=HTMLResponse)
    async def login_page(request: Request, next: str | None = None) -> Response:
        if access_key is None:
            return RedirectResponse("/", status_code=303)
        target = sanitize_next(next)
        if has_valid_session(request.headers.get("cookie"), session_secret):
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
            response = RedirectResponse(target, status_code=303)
            response.headers.append("set-cookie", build_session_cookie(session_secret))
            return response
        return HTMLResponse(
            render_login_page(
                next_path=target,
                error="That key is not correct. Check the terminal output and try again.",
            ),
            status_code=401,
        )

    @app.get("/logout")
    async def logout() -> Response:
        response = RedirectResponse("/login" if access_key is not None else "/", status_code=303)
        response.headers.append(
            "set-cookie",
            build_session_cookie(session_secret, clear=True),
        )
        return response

    @app.api_route("/libraries/{library_id}/tracks/{track_id}/audio", methods=["GET", "HEAD"])
    async def track_audio(library_id: str, track_id: int) -> Response:
        try:
            service = manager.get_library(library_id)
        except WaveTwinError:
            return JSONResponse({"detail": "Library registry could not be read."}, status_code=503)
        if service is None:
            return JSONResponse({"detail": "Library not found."}, status_code=404)
        try:
            path = service.audio_file_for(track_id)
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

    @ui.page("/", title="Wave Twin")
    def home_page(browse: str | None = None) -> None:
        _render_home(manager, browse)

    @ui.page("/libraries/{library_id}", title="Wave Twin")
    def library_page(
        library_id: str,
        removed: str | None = None,
        count: str | None = None,
        marked: str | None = None,
    ) -> None:
        _render_library(manager, library_id, removed=removed, count=count, marked=marked)

    @ui.page("/libraries/{library_id}/groups/{group_id}", title="Wave Twin")
    def group_page(library_id: str, group_id: str) -> None:
        _render_group(manager, library_id, group_id)

    @ui.page("/libraries/{library_id}/false-positives", title="Wave Twin")
    def false_positives_page(library_id: str) -> None:
        _render_false_positives(manager, library_id)

    @ui.page("/libraries/{library_id}/removed", title="Wave Twin")
    def removed_page(library_id: str) -> None:
        _render_removed(manager, library_id)

    @ui.page("/libraries/{library_id}/removals/recommended", title="Wave Twin")
    def bulk_review_page(library_id: str) -> None:
        _render_bulk_review(manager, library_id)

    @ui.page("/libraries/{library_id}/removals/{token}", title="Wave Twin")
    def review_page(library_id: str, token: str) -> None:
        _render_review_screen(manager, library_id, token)
