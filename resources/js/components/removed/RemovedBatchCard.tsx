import { router } from '@inertiajs/react';
import { Archive, ArchiveRestore, Loader2, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { ErrorAlert, Panel } from '@/components/Panels';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { countLabel, ensureNotMovedNotice, formatBytes, formatWhenPrefix, restoreConflictDetails } from '@/lib/format';
import type { RemovedBatch, RestoreResult } from '@/lib/types';
import { cn } from '@/lib/utils';

interface RemovedBatchCardProps {
    libraryId: string;
    batch: RemovedBatch;
    restoreResult: RestoreResult | null;
    onDismissResult: () => void;
}

export function RemovedBatchCard({ libraryId, batch, restoreResult, onDismissResult }: RemovedBatchCardProps) {
    const [pending, setPending] = useState(false);
    const inFlight = useRef(false);
    const alertRef = useRef<HTMLDivElement>(null);
    const fileCount = typeof batch.fileCount === 'number' ? batch.fileCount : (batch.files?.length ?? 0);
    const matchingResult = restoreResult && restoreResult.batchId === batch.id ? restoreResult : null;
    const restored = batch.state === 'restored' || matchingResult?.status === 'restored';
    const showError = Boolean(matchingResult && matchingResult.status !== 'restored');
    const files = batch.files ?? [];

    useEffect(() => {
        if (showError) {
            alertRef.current?.focus({ preventScroll: true });
        }
    }, [matchingResult, showError]);

    const whenIso = restored ? (batch.restoredAt ?? batch.createdAt) : batch.createdAt;
    const when = formatWhenPrefix(whenIso, restored ? 'Restored' : 'Removed');
    const keeperSummary = batch.keeperSummary?.trim();

    const restore = () => {
        if (inFlight.current) {
            return;
        }

        inFlight.current = true;
        setPending(true);
        router.post(
            `/libraries/${libraryId}/batches/${batch.id}/restore`,
            { from: 'removed' },
            {
                preserveScroll: true,
                onStart: () => setPending(true),
                onFinish: () => {
                    inFlight.current = false;
                    setPending(false);
                },
            },
        );
    };

    const { existingPaths, messages: conflictMessages } = restoreConflictDetails(
        matchingResult?.existingPaths,
        matchingResult?.conflicts,
    );
    const errorMessage = matchingResult
        ? matchingResult.status === 'conflict'
            ? existingPaths.length === 0 && conflictMessages.length === 0 && matchingResult.message
                ? ensureNotMovedNotice(matchingResult.message, 'No files were moved.')
                : 'No files were moved.'
            : ensureNotMovedNotice(matchingResult.message, 'The files could not be restored')
        : '';

    return (
        <Panel className={cn('gap-4', restored && 'text-muted-foreground')}>
            <div className="flex items-start justify-between gap-3">
                <div className="min-w-0 space-y-1">
                    <h2
                        className={cn(
                            'text-[16px] font-semibold leading-snug',
                            restored ? 'text-muted-foreground' : 'text-foreground',
                        )}
                    >
                        {countLabel(fileCount, 'file')} · {formatBytes(batch.totalBytes ?? 0)}
                    </h2>
                    <p className="text-[13px] leading-[1.45] text-muted-foreground">
                        <time dateTime={whenIso} title={when.title}>
                            <span className="sm:hidden">{when.mobile}</span>
                            <span className="hidden sm:inline">{when.desktop}</span>
                        </time>
                    </p>
                    {keeperSummary && (
                        <p className="truncate text-[13px] leading-[1.45] text-muted-foreground" title={keeperSummary}>
                            Kept: {keeperSummary}
                        </p>
                    )}
                </div>
                {restored ? (
                    <Badge className="shrink-0 gap-1 rounded-md border-transparent bg-ok-soft px-2 py-0.5 text-[12px] font-medium text-ok">
                        <ArchiveRestore aria-hidden="true" className="size-3.5" />
                        Restored
                    </Badge>
                ) : (
                    <Badge className="shrink-0 gap-1 rounded-md border-transparent bg-quarantine-soft px-2 py-0.5 text-[12px] font-medium text-quarantine">
                        <Archive aria-hidden="true" className="size-3.5" />
                        In quarantine
                    </Badge>
                )}
            </div>

            {files.length > 0 && (
                <ul className="divide-y divide-border">
                    {files.map((file, index) => (
                        <li
                            key={`${file.filename}-${index}`}
                            className="flex items-start justify-between gap-3 py-2.5 first:pt-0 last:pb-0"
                        >
                            <div className="min-w-0">
                                <div
                                    className={cn(
                                        'break-words text-[14px] font-medium leading-snug',
                                        restored ? 'text-muted-foreground' : 'text-foreground',
                                    )}
                                >
                                    {file.filename}
                                </div>
                                {file.relativeDir && (
                                    <div className="mt-0.5 break-words font-mono text-[12px] text-muted-foreground">
                                        {file.relativeDir}
                                    </div>
                                )}
                            </div>
                            <div className="shrink-0 text-right text-[13px] text-muted-foreground tnum">
                                {formatBytes(file.sizeBytes ?? 0)}
                            </div>
                        </li>
                    ))}
                </ul>
            )}

            {showError && matchingResult && (
                <div ref={alertRef} tabIndex={-1} className="focus-target relative rounded-xl">
                    <ErrorAlert className="rounded-xl pr-12">
                        <p className="font-medium text-foreground">Could not restore this batch</p>
                        <p className="mt-1">{errorMessage}</p>
                        {existingPaths.length > 0 && (
                            <>
                                <p className="mt-2 font-medium text-foreground">These paths already exist:</p>
                                <ul className="mt-1 space-y-1 font-mono text-[12px] leading-[1.5] wrap-anywhere">
                                    {existingPaths.map((path, index) => (
                                        <li key={`${path}-${index}`}>{path}</li>
                                    ))}
                                </ul>
                                <p className="mt-2 text-muted-foreground">
                                    Move or rename those files, then try again.
                                </p>
                            </>
                        )}
                        {conflictMessages.length > 0 && (
                            <>
                                <p className="mt-2 font-medium text-foreground">Conflicts:</p>
                                <ul className="mt-1 space-y-1 text-[12px] leading-[1.5] wrap-anywhere">
                                    {conflictMessages.map((message, index) => (
                                        <li key={`${message}-${index}`}>{message}</li>
                                    ))}
                                </ul>
                            </>
                        )}
                    </ErrorAlert>
                    <button
                        type="button"
                        onClick={onDismissResult}
                        aria-label="Dismiss"
                        title="Dismiss"
                        className="absolute top-1 right-1 inline-flex size-11 items-center justify-center rounded-lg text-muted-foreground transition-fast hover:bg-accent hover:text-foreground"
                    >
                        <X aria-hidden="true" className="size-4" />
                    </button>
                </div>
            )}

            {!restored && (
                <div className="flex flex-col border-t border-border pt-3 sm:flex-row sm:justify-end">
                    <Button
                        type="button"
                        variant="outline"
                        disabled={pending}
                        aria-busy={pending || undefined}
                        onClick={restore}
                        className="w-full sm:w-auto"
                    >
                        {pending ? (
                            <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                        ) : (
                            <ArchiveRestore aria-hidden="true" className="size-4" />
                        )}
                        {pending ? 'Restoring...' : `Restore ${countLabel(fileCount, 'file')}`}
                    </Button>
                </div>
            )}
        </Panel>
    );
}
