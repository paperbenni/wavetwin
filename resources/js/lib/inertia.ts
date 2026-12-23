import { usePage } from '@inertiajs/react';
import type {
    FlashPayload,
    LibraryErrorValue,
    LibraryNotice,
    RestoreResult,
    RestoreStatus,
    ScanState,
    SharedProps,
} from './types';

function isRecord(value: unknown): value is Record<string, unknown> {
    return typeof value === 'object' && value !== null && !Array.isArray(value);
}

export function readFlash(page: { props?: Record<string, unknown>; flash?: unknown }): FlashPayload {
    const props = isRecord(page.props) ? page.props : {};
    const propFlash = isRecord(props.flash) ? (props.flash as FlashPayload) : {};
    const topFlash = isRecord(page.flash) ? (page.flash as FlashPayload) : {};
    return { ...propFlash, ...topFlash };
}

export function useFlash(): FlashPayload {
    const page = usePage<SharedProps>();
    return readFlash(page as unknown as { props?: Record<string, unknown>; flash?: unknown });
}

export function useSharedProps<T extends SharedProps = SharedProps>(): T {
    const page = usePage<T>();
    return page.props;
}

export function firstError(errors: Record<string, unknown> | undefined | null, key: string): string | null {
    const raw = errors?.[key];

    if (Array.isArray(raw)) {
        const first = raw.find((item) => typeof item === 'string' && item.length > 0);
        return typeof first === 'string' ? first : null;
    }

    return typeof raw === 'string' && raw.length > 0 ? raw : null;
}

export function errorMessage(value: unknown): string | null {
    if (typeof value === 'string' && value.trim().length > 0) {
        return value;
    }

    if (isRecord(value) && typeof value.message === 'string' && value.message.trim().length > 0) {
        return value.message;
    }

    return null;
}

export function getLibraryError(props: Record<string, unknown>): string | null {
    const value = (props.libraryError ?? (isRecord(props.library) ? props.library.error : null)) as LibraryErrorValue;
    return errorMessage(value);
}

export function isScanActive(scan?: ScanState | null): boolean {
    const phase = scan?.phase;
    return phase === 'discovering' || phase === 'fingerprinting' || phase === 'analyzing';
}

export function isScanTerminal(scan?: ScanState | null): boolean {
    return scan?.phase === 'done' || scan?.phase === 'failed';
}

function normalizeRestoreStatus(value: unknown): RestoreStatus {
    return value === 'restored' || value === 'conflict' || value === 'error' ? value : 'error';
}

export function normalizeRestoreResult(raw: unknown): RestoreResult | null {
    if (!isRecord(raw)) {
        return null;
    }

    const batchId =
        typeof raw.batchId === 'string' ? raw.batchId : typeof raw.batch_id === 'string' ? raw.batch_id : undefined;
    const fileCount =
        typeof raw.fileCount === 'number'
            ? raw.fileCount
            : typeof raw.file_count === 'number'
              ? raw.file_count
              : undefined;
    const totalBytes =
        typeof raw.totalBytes === 'number'
            ? raw.totalBytes
            : typeof raw.total_bytes === 'number'
              ? raw.total_bytes
              : undefined;
    const conflicts = Array.isArray(raw.conflicts)
        ? raw.conflicts.filter((item): item is string => typeof item === 'string')
        : undefined;
    const existingPathsRaw = raw.existingPaths ?? raw.existing_paths;
    const existingPaths = Array.isArray(existingPathsRaw)
        ? existingPathsRaw.filter((item): item is string => typeof item === 'string')
        : undefined;

    return {
        batchId,
        status: normalizeRestoreStatus(raw.status),
        fileCount,
        totalBytes,
        message: typeof raw.message === 'string' ? raw.message : undefined,
        conflicts,
        existingPaths,
        code: typeof raw.code === 'string' ? raw.code : undefined,
    };
}

function numberOrUndefined(value: unknown): number | undefined {
    return typeof value === 'number' && Number.isFinite(value) ? value : undefined;
}

function normalizeNotice(raw: unknown): LibraryNotice | null {
    if (!isRecord(raw) || typeof raw.type !== 'string') {
        return null;
    }

    if (raw.type === 'removed') {
        return {
            type: 'removed',
            batchId:
                typeof raw.batchId === 'string'
                    ? raw.batchId
                    : typeof raw.batch_id === 'string'
                      ? raw.batch_id
                      : undefined,
            fileCount: numberOrUndefined(raw.fileCount ?? raw.file_count),
            totalBytes: numberOrUndefined(raw.totalBytes ?? raw.total_bytes),
        };
    }

    if (raw.type === 'restored') {
        const status = raw.status === 'restored' || raw.status === 'conflict' ? raw.status : 'error';
        const conflicts = Array.isArray(raw.conflicts)
            ? raw.conflicts.filter((item): item is string => typeof item === 'string')
            : undefined;
        const existingPathsRaw = raw.existingPaths ?? raw.existing_paths;
        const existingPaths = Array.isArray(existingPathsRaw)
            ? existingPathsRaw.filter((item): item is string => typeof item === 'string')
            : undefined;
        return {
            type: 'restored',
            status,
            batchId:
                typeof raw.batchId === 'string'
                    ? raw.batchId
                    : typeof raw.batch_id === 'string'
                      ? raw.batch_id
                      : undefined,
            fileCount: numberOrUndefined(raw.fileCount ?? raw.file_count),
            totalBytes: numberOrUndefined(raw.totalBytes ?? raw.total_bytes),
            message: typeof raw.message === 'string' ? raw.message : undefined,
            conflicts,
            existingPaths,
        };
    }

    if (raw.type === 'false_positive') {
        return { type: 'false_positive' };
    }

    return null;
}

export function pickNotice(pageProps: Record<string, unknown>, flash: FlashPayload): LibraryNotice | null {
    return (
        normalizeNotice(flash.libraryNotice) ??
        normalizeNotice(pageProps.libraryNotice) ??
        normalizeNotice(pageProps.notice)
    );
}

export function pickRestoreResult(pageProps: Record<string, unknown>, flash: FlashPayload): RestoreResult | null {
    return normalizeRestoreResult(flash.restoreResult) ?? normalizeRestoreResult(pageProps.restoreResult);
}

export function noticeSignature(notice: LibraryNotice | null): string {
    if (!notice) {
        return '';
    }

    if (notice.type === 'removed') {
        return `removed:${notice.batchId ?? ''}:${notice.fileCount ?? ''}:${notice.totalBytes ?? ''}`;
    }

    if (notice.type === 'restored') {
        return `restored:${notice.status}:${notice.batchId ?? ''}:${notice.fileCount ?? ''}:${notice.message ?? ''}:${(notice.conflicts ?? []).join('|')}:${(notice.existingPaths ?? []).join('|')}`;
    }

    return 'false_positive';
}
