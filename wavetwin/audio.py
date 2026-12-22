"""External audio tool wrappers: fpcalc fingerprints and ffprobe metadata."""

from __future__ import annotations

import json
import os
import re
import subprocess
import sys
from collections.abc import Sequence
from pathlib import Path

from wavetwin.domain import AudioMetadata, AudioProcessingError, MissingToolsError

TOOL_TIMEOUT_SECONDS = 300
_PROC_FD_PATTERN = re.compile(r"^/(?:proc|dev)/self/fd/([0-9]+)$")
_USE_PROC_FD = sys.platform.startswith("linux") and os.path.isdir("/proc/self/fd")


def tool_input_path(fd: int, fallback_path: str | Path) -> str:
    """Return an input path external tools can open for an already open file.

    On Linux, /proc/self/fd is passed together with pass_fds so tools read the
    validated open file description rather than resolving a pathname that could
    be swapped by another process. Other platforms fall back to the pathname;
    callers still verify the descriptor and pathname before and after tools run.
    """
    if _USE_PROC_FD:
        return f"/proc/self/fd/{fd}"
    return str(fallback_path)


def _pass_fds_for_command(command: Sequence[str]) -> tuple[int, ...]:
    """Return file descriptors referenced through /proc/self/fd in a command."""
    descriptors: set[int] = set()
    for argument in command:
        match = _PROC_FD_PATTERN.fullmatch(argument)
        if match is not None:
            descriptors.add(int(match.group(1)))
    return tuple(sorted(descriptors))


def missing_audio_tools() -> list[str]:
    """Return the names of missing external tools."""
    missing: list[str] = []
    for tool, package in (("fpcalc", "libchromaprint-tools"), ("ffprobe", "ffmpeg")):
        try:
            result = subprocess.run(
                [tool, "-version"],
                capture_output=True,
                text=True,
                timeout=15,
                check=False,
            )
        except (OSError, subprocess.TimeoutExpired):
            missing.append(f"{tool} ({package})")
            continue
        if result.returncode != 0:
            missing.append(f"{tool} ({package})")
    return missing


def ensure_audio_tools() -> None:
    """Raise MissingToolsError with install hints when fpcalc or ffprobe is missing."""
    missing = missing_audio_tools()
    if missing:
        raise MissingToolsError(missing)


def install_hint_text() -> str:
    """Return plain install instructions for fpcalc and ffprobe."""
    return (
        "Install fpcalc (libchromaprint-tools) and ffprobe (ffmpeg):\n"
        "  Debian/Ubuntu: sudo apt install libchromaprint-tools ffmpeg\n"
        "  macOS: brew install chromaprint ffmpeg"
    )


def _run_tool(command: list[str], *, description: str) -> str:
    pass_fds = _pass_fds_for_command(command) if os.name == "posix" else ()
    try:
        if pass_fds:
            result = subprocess.run(
                command,
                capture_output=True,
                text=True,
                timeout=TOOL_TIMEOUT_SECONDS,
                check=False,
                pass_fds=pass_fds,
            )
        else:
            result = subprocess.run(
                command,
                capture_output=True,
                text=True,
                timeout=TOOL_TIMEOUT_SECONDS,
                check=False,
            )
    except FileNotFoundError as exc:
        raise AudioProcessingError(f"{command[0]} is not installed.") from exc
    except subprocess.TimeoutExpired as exc:
        raise AudioProcessingError(f"{description} timed out.") from exc
    except OSError as exc:
        raise AudioProcessingError(f"{description} could not run: {exc}") from exc
    if result.returncode != 0:
        detail = (result.stderr or result.stdout or "").strip().splitlines()
        summary = detail[-1][:300] if detail else f"exit code {result.returncode}"
        raise AudioProcessingError(f"{description} failed: {summary}")
    return result.stdout


def fingerprint_file(path: str | Path) -> tuple[tuple[int, ...], float]:
    """Return the full-length raw chromaprint fingerprint and duration for a file.

    fpcalc receives -length 0, which disables its default cap so files longer
    than 120 seconds are fingerprinted completely. Raises AudioProcessingError
    if fpcalc fails, returns invalid JSON or returns an empty fingerprint.
    """
    output = _run_tool(
        ["fpcalc", "-length", "0", "-raw", "-json", str(path)],
        description="fpcalc",
    )
    try:
        payload = json.loads(output)
    except json.JSONDecodeError as exc:
        raise AudioProcessingError("fpcalc returned unreadable output.") from exc
    raw = payload.get("fingerprint")
    if isinstance(raw, list):
        try:
            values = tuple(int(value) for value in raw)
        except (TypeError, ValueError) as exc:
            raise AudioProcessingError("fpcalc returned an invalid fingerprint.") from exc
    elif isinstance(raw, str):
        try:
            values = tuple(int(part) for part in raw.split(",") if part.strip())
        except ValueError as exc:
            raise AudioProcessingError("fpcalc returned an invalid fingerprint.") from exc
    else:
        raise AudioProcessingError("fpcalc returned no fingerprint.")
    if not values:
        raise AudioProcessingError("fpcalc returned an empty fingerprint.")
    try:
        duration = float(payload.get("duration", 0.0) or 0.0)
    except (TypeError, ValueError):
        duration = 0.0
    return values, duration


def _tag_value(tags: dict[str, object], *names: str) -> str:
    lowered = {str(key).lower(): value for key, value in tags.items()}
    for name in names:
        value = lowered.get(name)
        if isinstance(value, str) and value.strip():
            return value.strip()
    return ""


def _parse_float(value: object, default: float = 0.0) -> float:
    if isinstance(value, (int, float, str)):
        try:
            return float(value)
        except ValueError:
            return default
    return default


def _parse_int(value: object, default: int = 0) -> int:
    if isinstance(value, (int, float, str)):
        try:
            return int(float(value))
        except ValueError:
            return default
    return default


def probe_file(path: str | Path) -> AudioMetadata:
    """Extract duration, format, bitrate, sample rate and tags with ffprobe.

    Raises AudioProcessingError when ffprobe fails or finds no audio stream.
    """
    output = _run_tool(
        [
            "ffprobe",
            "-v",
            "quiet",
            "-show_format",
            "-show_streams",
            "-select_streams",
            "a:0",
            "-of",
            "json",
            str(path),
        ],
        description="ffprobe",
    )
    try:
        payload = json.loads(output)
    except json.JSONDecodeError as exc:
        raise AudioProcessingError("ffprobe returned unreadable output.") from exc
    raw_streams = payload.get("streams")
    streams: list[object] = raw_streams if isinstance(raw_streams, list) else []
    if not streams:
        raise AudioProcessingError("ffprobe found no audio stream.")
    first_stream = streams[0]
    audio_stream: dict[str, object] = first_stream if isinstance(first_stream, dict) else {}
    raw_format = payload.get("format")
    format_info: dict[str, object] = raw_format if isinstance(raw_format, dict) else {}
    raw_format_tags = format_info.get("tags")
    format_tags: dict[str, object] = raw_format_tags if isinstance(raw_format_tags, dict) else {}
    raw_stream_tags = audio_stream.get("tags")
    stream_tags: dict[str, object] = raw_stream_tags if isinstance(raw_stream_tags, dict) else {}
    merged_tags: dict[str, object] = {**stream_tags, **format_tags}

    duration = _parse_float(format_info.get("duration"))
    if duration <= 0:
        duration = _parse_float(audio_stream.get("duration"))
    bitrate = _parse_int(format_info.get("bit_rate"))
    if bitrate <= 0:
        bitrate = _parse_int(audio_stream.get("bit_rate"))
    sample_rate = _parse_int(audio_stream.get("sample_rate"))
    codec = str(audio_stream.get("codec_name") or "unknown")
    filename = str(format_info.get("filename") or "")
    if not filename:
        filename = os.path.basename(str(path))
    return AudioMetadata(
        filename=filename,
        duration=duration,
        bitrate=bitrate,
        sample_rate=sample_rate,
        codec=codec,
        title=_tag_value(merged_tags, "title"),
        artist=_tag_value(merged_tags, "artist"),
        album=_tag_value(merged_tags, "album"),
    )
