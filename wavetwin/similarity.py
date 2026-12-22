"""Fingerprint comparison rules shared by analysis and confirmation."""

from __future__ import annotations

from collections.abc import Sequence
from difflib import SequenceMatcher

from wavetwin.domain import (
    DURATION_TOLERANCE_SECONDS,
    SIMILARITY_QUICK_THRESHOLD,
    SIMILARITY_THRESHOLD,
)


def fingerprints_direct_match(
    first: Sequence[int],
    first_duration: float,
    second: Sequence[int],
    second_duration: float,
) -> bool:
    """Return whether two fingerprints are directly considered duplicates.

    Durations must differ by at most 3.0 seconds and the SequenceMatcher ratio
    must be strictly above 0.80 after the 0.60 quick_ratio prefilter.
    """
    if not first or not second:
        return False
    if abs(first_duration - second_duration) > DURATION_TOLERANCE_SECONDS:
        return False
    matcher = SequenceMatcher(None, first, second)
    if matcher.quick_ratio() < SIMILARITY_QUICK_THRESHOLD:
        return False
    return matcher.ratio() > SIMILARITY_THRESHOLD


def fingerprint_similarity(first: Sequence[int], second: Sequence[int]) -> float:
    """Return the full SequenceMatcher ratio for display purposes."""
    if not first or not second:
        return 0.0
    return SequenceMatcher(None, first, second).ratio()
