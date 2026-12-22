"""Markdown report generation for legacy CLI scans."""

from __future__ import annotations

from pathlib import Path

from wavetwin.domain import AnalysisResult, DuplicateGroup, Track, quality_breakdown
from wavetwin.formatting import (
    format_bitrate,
    format_duration,
    format_points,
    format_sample_rate,
    format_size,
    format_timestamp,
    utc_now_iso,
)


def _cell(value: object) -> str:
    return str(value).replace("|", "\\|").replace("\n", " ").strip()


def _format_kind(track: Track) -> str:
    suffix = Path(track.path).suffix.lstrip(".").upper()
    return suffix or (track.codec.upper() if track.codec else "Unknown")


def _write_group(lines: list[str], index: int, group: DuplicateGroup) -> None:
    keeper = group.keeper()
    breakdown = quality_breakdown(keeper)
    title = keeper.title.strip() or keeper.filename
    lines.append(f"## Group {index}: {title}")
    lines.append("")
    lines.append(f"- Group id: `{group.id}`")
    lines.append(f"- Recommended keeper: `{keeper.path}`")
    lines.append(
        "- Quality score: "
        f"{breakdown.total:.1f} ("
        + ", ".join(
            f"{component.label} +{format_points(component.points)}"
            for component in breakdown.components
        )
        + ")"
    )
    lines.append(f"- Reclaimable space: {format_size(group.reclaimable_bytes)}")
    lines.append("")
    lines.append(
        "| Keep | Filename | Format | Bitrate | Sample rate | Size | Duration | Score | Path |"
    )
    lines.append("| --- | --- | --- | --- | --- | --- | --- | --- | --- |")
    for track in group.tracks:
        score = quality_breakdown(track).total
        keep_mark = "Yes" if track.id == group.recommended_keeper_id else "No"
        lines.append(
            "| "
            + " | ".join(
                [
                    keep_mark,
                    _cell(track.filename),
                    _cell(_format_kind(track)),
                    _cell(format_bitrate(track.bitrate)),
                    _cell(format_sample_rate(track.sample_rate)),
                    _cell(format_size(track.size)),
                    _cell(format_duration(track.duration)),
                    f"{score:.1f}",
                    _cell(f"`{track.path}`"),
                ]
            )
            + " |"
        )
    lines.append("")


def render_report(analysis: AnalysisResult, library_root: str | Path | None = None) -> str:
    """Render a Markdown report for the current analysis."""
    lines = [
        "# Wave Twin duplicate report",
        "",
        f"Generated on: {format_timestamp(utc_now_iso())}",
    ]
    if library_root is not None:
        lines.append(f"Library: `{library_root}`")
    lines.append("")
    total_reclaimable = sum(group.reclaimable_bytes for group in analysis.groups)
    group_word = "group" if len(analysis.groups) == 1 else "groups"
    lines.append(f"Found {len(analysis.groups)} duplicate {group_word}.")
    lines.append(f"Potential space saving: {format_size(total_reclaimable)}")
    lines.append("")
    if not analysis.groups:
        lines.append("No duplicate groups were found.")
        lines.append("")
    for index, group in enumerate(analysis.groups, start=1):
        _write_group(lines, index, group)
    return "\n".join(lines).rstrip() + "\n"


def generate_report(
    analysis: AnalysisResult,
    report_file: str | Path,
    library_root: str | Path | None = None,
) -> Path:
    """Write a Markdown report to report_file."""
    destination = Path(report_file).expanduser()
    destination.parent.mkdir(parents=True, exist_ok=True)
    destination.write_text(render_report(analysis, library_root), encoding="utf-8")
    return destination
