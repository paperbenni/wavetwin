"""Small formatting helpers shared by the CLI, reports and web pages."""

from __future__ import annotations

from datetime import UTC, datetime


def format_size(size_bytes: int | float) -> str:
    """Format a byte count in binary units with one decimal place."""
    value = float(size_bytes)
    sign = "-" if value < 0 else ""
    value = abs(value)
    for unit in ("B", "KB", "MB", "GB"):
        if value < 1024.0:
            if unit == "B":
                return f"{sign}{int(value)} B"
            return f"{sign}{value:.1f} {unit}"
        value /= 1024.0
    return f"{sign}{value:.1f} TB"


def format_bitrate(bitrate_bps: int) -> str:
    """Format a bitrate in bits per second for display."""
    if bitrate_bps <= 0:
        return "Unknown"
    return f"{round(bitrate_bps / 1000):d} kbps"


def format_sample_rate(sample_rate_hz: int) -> str:
    """Format a sample rate in hertz for display."""
    if sample_rate_hz <= 0:
        return "Unknown"
    if sample_rate_hz % 1000 == 0:
        return f"{sample_rate_hz // 1000:d} kHz"
    return f"{sample_rate_hz / 1000:g} kHz"


def format_duration(seconds: float) -> str:
    """Format a duration in seconds. Long tracks use minutes and seconds."""
    if seconds < 0:
        seconds = 0.0
    if seconds < 60:
        return f"{seconds:.1f} s"
    total_seconds = round(seconds)
    minutes, remainder = divmod(total_seconds, 60)
    return f"{minutes:d}:{remainder:02d}"


def utc_now() -> datetime:
    """Return the current time in UTC."""
    return datetime.now(UTC)


def utc_now_iso() -> str:
    """Return the current UTC time as an ISO 8601 string with second precision."""
    return utc_now().isoformat(timespec="seconds")


def format_timestamp(timestamp: str | None) -> str:
    """Format an ISO 8601 timestamp as a short UTC date and time."""
    if not timestamp:
        return "Never"
    try:
        parsed = datetime.fromisoformat(timestamp)
    except ValueError:
        return timestamp
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=UTC)
    return parsed.astimezone(UTC).strftime("%Y-%m-%d %H:%M UTC")


def pluralize_files(count: int) -> str:
    """Return '1 file' or 'N files'."""
    return f"{count} {'file' if count == 1 else 'files'}"


def removal_phrase(count: int) -> str:
    """Return the exact typed phrase required to confirm a removal."""
    return f"remove {count} {'file' if count == 1 else 'files'}"


def format_points(points: float) -> str:
    """Format a quality score contribution without noisy trailing zeros."""
    if float(points).is_integer():
        return f"{points:.0f}"
    return f"{points:.1f}"
