"""Test helpers: real WAV generation and synthetic service seeding."""

from __future__ import annotations

import math
import os
import random
import struct
import wave
from dataclasses import dataclass
from pathlib import Path

from wavetwin.domain import DiscoveredFile, Track
from wavetwin.library import LibraryManager, LibraryService


def make_wav(
    path: Path,
    *,
    seconds: float = 4.0,
    freq: float = 220.0,
    rate: int = 44100,
    amplitude: int = 12000,
    seed: int | None = None,
) -> Path:
    """Write a small 16-bit mono WAV file with a deterministic tone or noise."""
    path.parent.mkdir(parents=True, exist_ok=True)
    total_frames = int(rate * seconds)
    if seed is not None:
        rng = random.Random(seed)
        samples = bytearray()
        for _ in range(total_frames):
            value = int(amplitude * (rng.random() * 2.0 - 1.0))
            samples.extend(struct.pack("<h", value))
        frames = bytes(samples)
    else:
        frames_bytes = bytearray()
        for index in range(total_frames):
            t = index / rate
            sweep = freq + 80.0 * math.sin(2.0 * math.pi * 1.5 * t)
            modulation = 0.6 + 0.4 * math.sin(2.0 * math.pi * 0.7 * t)
            value = int(amplitude * modulation * math.sin(2.0 * math.pi * sweep * t))
            frames_bytes.extend(struct.pack("<h", max(-32768, min(32767, value))))
        frames = bytes(frames_bytes)
    with wave.open(str(path), "wb") as handle:
        handle.setnchannels(1)
        handle.setsampwidth(2)
        handle.setframerate(rate)
        handle.writeframes(frames)
    return path


def make_duplicate_library(root: Path) -> dict[str, Path]:
    """Create a library with one duplicate pair and one distinct track."""
    root.mkdir(parents=True, exist_ok=True)
    first = make_wav(root / "first.wav")
    second = make_wav(root / "nested" / "second.wav", amplitude=7000)
    distinct = make_wav(root / "distinct.wav", seconds=9.0, freq=900.0, seed=7)
    return {"first": first, "second": second, "distinct": distinct}


def fingerprint_csv(fingerprint: tuple[int, ...]) -> bytes:
    """Serialize a synthetic fingerprint as test file content."""
    return ",".join(str(value) for value in fingerprint).encode("utf-8")


@dataclass(frozen=True)
class SeedSpec:
    """Description of one synthetic track for LibraryService tests."""

    relative: str
    fingerprint: tuple[int, ...]
    duration: float = 10.0
    content: bytes | None = None
    bitrate: int = 320_000
    sample_rate: int = 96_000
    codec: str = "flac"
    title: str = ""
    artist: str = ""
    album: str = ""


def seed_library(
    manager: LibraryManager, root: Path, specs: list[SeedSpec]
) -> tuple[LibraryService, dict[str, int]]:
    """Create files, register a library and seed processed tracks in its DB."""
    root.mkdir(parents=True, exist_ok=True)
    root = root.resolve()
    discovered: list[DiscoveredFile] = []
    for spec in specs:
        path = root / spec.relative
        path.parent.mkdir(parents=True, exist_ok=True)
        content = spec.content if spec.content is not None else fingerprint_csv(spec.fingerprint)
        path.write_bytes(content)
        info = os.lstat(path)
        discovered.append(
            DiscoveredFile(
                path=str(path),
                filename=path.name,
                size=info.st_size,
                mtime=info.st_mtime,
            )
        )
    service, _is_new = manager.open_library(root)
    service.db.sync_discovered(discovered)
    pending = {track.path: track for track in service.db.pending_tracks()}
    ids: dict[str, int] = {}
    for spec in specs:
        path_text = str(root / spec.relative)
        track = pending[path_text]
        service.db.mark_track_processed(
            track.id,
            fingerprint=spec.fingerprint,
            filename=Path(spec.relative).name,
            duration=spec.duration,
            bitrate=spec.bitrate,
            sample_rate=spec.sample_rate,
            codec=spec.codec,
            title=spec.title,
            artist=spec.artist,
            album=spec.album,
        )
        ids[spec.relative] = track.id
    return service, ids


def find_track(service: LibraryService, relative: str) -> Track:
    """Return the current track for a seeded relative path."""
    path = str(service.root / relative)
    for track in service.db.all_tracks():
        if track.path == path:
            return track
    raise AssertionError(f"Track not found: {relative}")
