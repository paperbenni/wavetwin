export function pluralize(count: number, singular: string, plural?: string): string {
    return count === 1 ? singular : (plural ?? `${singular}s`);
}

export function countLabel(count: number, singular: string, plural?: string): string {
    return `${count} ${pluralize(count, singular, plural)}`;
}

export function formatBytes(bytes: number | null | undefined): string {
    const value = typeof bytes === 'number' && Number.isFinite(bytes) ? Math.max(0, bytes) : 0;

    if (value < 1024) {
        return `${Math.round(value)} B`;
    }

    const units = ['KB', 'MB', 'GB', 'TB'];
    let size = value / 1024;
    let index = 0;

    while (size >= 1024 && index < units.length - 1) {
        size /= 1024;
        index += 1;
    }

    return `${size.toFixed(1)} ${units[index]}`;
}

export function formatBitrate(kbps: number | null | undefined): string {
    const value = typeof kbps === 'number' && Number.isFinite(kbps) ? Math.round(kbps) : 0;
    return `${value} kbps`;
}

export function formatSampleRate(hz: number | null | undefined): string {
    const value = typeof hz === 'number' && Number.isFinite(hz) ? hz : 0;

    if (value >= 1000) {
        const khz = (value / 1000).toFixed(1).replace(/\.0$/, '');
        return `${khz} kHz`;
    }

    return `${Math.round(value)} Hz`;
}

export function formatDuration(seconds: number | null | undefined): string {
    const value = typeof seconds === 'number' && Number.isFinite(seconds) ? Math.max(0, Math.floor(seconds)) : 0;
    const hours = Math.floor(value / 3600);
    const minutes = Math.floor((value % 3600) / 60);
    const secs = value % 60;

    if (hours > 0) {
        return `${hours}:${String(minutes).padStart(2, '0')}:${String(secs).padStart(2, '0')}`;
    }

    return `${minutes}:${String(secs).padStart(2, '0')}`;
}

export function formatScore(score: number | null | undefined): string {
    const value = typeof score === 'number' && Number.isFinite(score) ? score : 0;
    return value.toFixed(1);
}

export function formatRatio(ratio: number | null | undefined): string {
    const value = typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 0;
    return `${(value * 100).toFixed(1)}%`;
}

export function formatSeconds(value: number | null | undefined): string {
    const n = typeof value === 'number' && Number.isFinite(value) ? value : 0;
    return `${n.toFixed(1)} s`;
}

export function formatPoints(points: number | null | undefined): string {
    const value = typeof points === 'number' && Number.isFinite(points) ? points : 0;
    const rounded = Math.round(value * 100) / 100;
    const sign = rounded >= 0 ? '+' : '';
    const text = Number.isInteger(rounded) ? String(rounded) : rounded.toFixed(2).replace(/0$/, '');

    return `${sign}${text}`;
}

function parseDate(value: string | null | undefined): Date | null {
    if (!value) {
        return null;
    }

    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? null : date;
}

export function formatDate(value: string | null | undefined): string {
    const date = parseDate(value);
    if (!date) {
        return '';
    }

    return new Intl.DateTimeFormat('en-GB', {
        day: 'numeric',
        month: 'short',
        year: 'numeric',
    }).format(date);
}

export function formatDateTime(value: string | null | undefined): string {
    const date = parseDate(value);
    if (!date) {
        return '';
    }

    const day = new Intl.DateTimeFormat('en-GB', {
        day: 'numeric',
        month: 'short',
        year: 'numeric',
    }).format(date);
    const time = new Intl.DateTimeFormat('en-GB', {
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
    }).format(date);

    return `${day}, ${time}`;
}

export function formatTime(value: string | null | undefined): string {
    const date = parseDate(value);
    if (!date) {
        return '';
    }

    return new Intl.DateTimeFormat('en-GB', {
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
    }).format(date);
}

export function relativeTimeWithin24h(value: string | null | undefined, now: Date = new Date()): string | null {
    const date = parseDate(value);
    if (!date) {
        return null;
    }

    const diff = now.getTime() - date.getTime();
    const future = diff < 0;
    const abs = Math.abs(diff);

    if (abs >= 24 * 60 * 60 * 1000) {
        return null;
    }

    if (abs < 45 * 1000) {
        return 'just now';
    }

    const minutes = Math.floor(abs / 60000);
    if (minutes < 60) {
        return `${minutes} ${pluralize(minutes, 'minute')} ${future ? 'from now' : 'ago'}`;
    }

    const hours = Math.floor(abs / 3600000);
    return `${hours} ${pluralize(hours, 'hour')} ${future ? 'from now' : 'ago'}`;
}

export function formatScanned(
    value: string | null | undefined,
    now: Date = new Date(),
): { label: string; title: string } {
    const date = parseDate(value);
    if (!date) {
        return { label: 'Not scanned yet', title: '' };
    }

    const relative = relativeTimeWithin24h(value, now);
    const absolute = formatDate(value);
    return {
        label: relative ? `Scanned ${relative}` : `Scanned ${absolute}`,
        title: formatDateTime(value),
    };
}

export function formatWhenPrefix(
    value: string | null | undefined,
    prefix: string,
    now: Date = new Date(),
): { mobile: string; desktop: string; title: string } {
    const date = parseDate(value);
    if (!date) {
        return { mobile: prefix, desktop: prefix, title: '' };
    }

    const relative = relativeTimeWithin24h(value, now);
    const absoluteDate = formatDate(value);
    const absoluteDateTime = formatDateTime(value);

    if (relative) {
        return {
            mobile: `${prefix} ${relative}`,
            desktop: `${prefix} ${relative} · ${absoluteDateTime}`,
            title: absoluteDateTime,
        };
    }

    return {
        mobile: `${prefix} ${absoluteDate}`,
        desktop: `${prefix} ${absoluteDateTime}`,
        title: absoluteDateTime,
    };
}

export function truncateMiddle(value: string, maxLength = 52): string {
    if (value.length <= maxLength || maxLength < 4) {
        return value;
    }

    const head = Math.ceil((maxLength - 1) * 0.55);
    const tail = Math.floor((maxLength - 1) * 0.45);
    return `${value.slice(0, head)}…${value.slice(-tail)}`;
}

export function ensurePeriod(
    message: string | null | undefined,
    fallback = 'The action could not be completed.',
): string {
    const text = (message ?? '').trim() || fallback;
    return /[.!?]$/.test(text) ? text : `${text}.`;
}

export function ensureNotMovedNotice(
    message: string | null | undefined,
    fallback = 'The action could not be completed.',
): string {
    const text = ensurePeriod(message, fallback);
    if (
        /no files were moved|nothing (?:was|were) moved|nothing more will move|files were (?:not|never) moved/i.test(
            text,
        )
    ) {
        return text;
    }
    return `${text} No files were moved.`;
}

export type RestoreConflictDetails = {
    existingPaths: string[];
    messages: string[];
};

export function restoreConflictDetails(
    existingPaths: string[] | null | undefined,
    conflicts: string[] | null | undefined,
): RestoreConflictDetails {
    const paths = [...(existingPaths ?? [])];
    const known = new Set(paths);
    return {
        existingPaths: paths,
        messages: (conflicts ?? []).filter((item) => !known.has(item)),
    };
}

export function joinParts(parts: Array<string | null | undefined | false>, separator = ' · '): string {
    return parts.filter((part): part is string => Boolean(part && part.trim().length > 0)).join(separator);
}
