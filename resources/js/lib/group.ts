import type { GroupCopy, GroupDetail, NormalizedPair, Pairwise } from './types';

export function normalizePairs(group: GroupDetail | null | undefined, topLevel?: Pairwise[] | null): NormalizedPair[] {
    const raw = topLevel ?? group?.pairwise ?? [];
    if (!Array.isArray(raw)) {
        return [];
    }

    const pairs: NormalizedPair[] = [];

    for (const item of raw) {
        if (!item || typeof item !== 'object') {
            continue;
        }

        const trackA = typeof item.trackA === 'number' ? item.trackA : typeof item.a === 'number' ? item.a : NaN;
        const trackB = typeof item.trackB === 'number' ? item.trackB : typeof item.b === 'number' ? item.b : NaN;
        if (Number.isNaN(trackA) || Number.isNaN(trackB)) {
            continue;
        }

        const ratio = typeof item.ratio === 'number' && Number.isFinite(item.ratio) ? item.ratio : 0;
        const durationDiffSec =
            typeof item.durationDiffSec === 'number' && Number.isFinite(item.durationDiffSec)
                ? item.durationDiffSec
                : 0;
        const direct = typeof item.direct === 'boolean' ? item.direct : ratio > 0.8 && durationDiffSec <= 3.0;

        pairs.push({
            trackA,
            trackB,
            ratio,
            durationDiffSec,
            direct,
            excluded: Boolean(item.excluded),
        });
    }

    return pairs;
}

export function findPair(pairs: NormalizedPair[], trackA: number, trackB: number): NormalizedPair | null {
    return (
        pairs.find(
            (pair) =>
                (pair.trackA === trackA && pair.trackB === trackB) ||
                (pair.trackA === trackB && pair.trackB === trackA),
        ) ?? null
    );
}

export function keeperValidity(
    copies: GroupCopy[],
    pairs: NormalizedPair[],
    keeperId: number,
): { valid: boolean; unmatched: GroupCopy[] } {
    const others = copies.filter((copy) => copy.trackId !== keeperId);

    if (copies.length <= 1) {
        return { valid: true, unmatched: [] };
    }

    if (pairs.length === 0) {
        return { valid: false, unmatched: others };
    }

    const unmatched = others.filter((copy) => {
        const pair = findPair(pairs, keeperId, copy.trackId);
        return !pair || !pair.direct;
    });

    return { valid: unmatched.length === 0, unmatched };
}

export function bridgeCopyIndex(
    copies: GroupCopy[],
    pairs: NormalizedPair[],
    firstIndex: number,
    secondIndex: number,
): number | null {
    for (let index = 0; index < copies.length; index += 1) {
        if (index === firstIndex || index === secondIndex) {
            continue;
        }

        const a = findPair(pairs, copies[firstIndex].trackId, copies[index].trackId);
        const b = findPair(pairs, copies[index].trackId, copies[secondIndex].trackId);

        if (a?.direct && b?.direct) {
            return index;
        }
    }

    return null;
}

export function keepCounts(copies: GroupCopy[], keeperId: number): { selectedIndex: number; otherCount: number } {
    const selectedIndex = Math.max(
        0,
        copies.findIndex((copy) => copy.trackId === keeperId),
    );
    return { selectedIndex, otherCount: Math.max(0, copies.length - 1) };
}

export function copyPath(copy: { relativeDir?: string; filename?: string; path?: string }): string {
    if (copy.path) {
        return copy.path;
    }

    return [copy.relativeDir, copy.filename].filter(Boolean).join('/');
}

export function groupTagline(group: GroupDetail | null | undefined): string {
    if (!group) {
        return '';
    }

    const direct = [group.artist, group.album].filter((part): part is string => Boolean(part && part.trim()));
    if (direct.length > 0) {
        return direct.join(' · ');
    }

    return (group.subtitle ?? '').trim();
}

export function tabCountsFrom(
    props: Record<string, unknown>,
    fallback?: { duplicates?: number; falsePositives?: number; removed?: number },
): { duplicates?: number; falsePositives?: number; removed?: number } {
    const raw = (props.tabCounts ?? props.counts ?? {}) as Record<string, unknown>;
    const pick = (...values: unknown[]): number | undefined => {
        for (const value of values) {
            if (typeof value === 'number' && Number.isFinite(value)) {
                return value;
            }
        }
        return undefined;
    };

    return {
        duplicates: pick(raw.duplicates, raw.groups, raw.groupCount, props.groupCount, fallback?.duplicates),
        falsePositives: pick(
            raw.falsePositives,
            raw.falsePositivePairs,
            raw.falsePositiveCount,
            props.falsePositiveCount,
            fallback?.falsePositives,
        ),
        removed: pick(
            raw.removed,
            raw.batches,
            raw.quarantined,
            raw.quarantinedBatches,
            props.batchCount,
            props.removedCount,
            props.quarantinedCount,
            fallback?.removed,
        ),
    };
}
