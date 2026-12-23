import { Link, router } from '@inertiajs/react';
import { Check, CheckCircle2, CircleAlert, Loader2, Undo2, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { Button, buttonVariants } from '@/components/ui/button';
import { countLabel, ensureNotMovedNotice, formatBytes, restoreConflictDetails } from '@/lib/format';
import type { LibraryNotice } from '@/lib/types';
import { cn } from '@/lib/utils';

interface LibraryNoticePanelProps {
    libraryId: string;
    notice: LibraryNotice;
    signature: string;
    onDismiss: () => void;
}

export function LibraryNoticePanel({ libraryId, notice, signature, onDismiss }: LibraryNoticePanelProps) {
    const headingRef = useRef<HTMLHeadingElement>(null);
    const [restorePending, setRestorePending] = useState(false);
    const restoreInFlight = useRef(false);

    useEffect(() => {
        headingRef.current?.focus({ preventScroll: true });
    }, [signature]);

    const restoreBatch = (batchId: string) => {
        if (restoreInFlight.current) {
            return;
        }

        restoreInFlight.current = true;
        setRestorePending(true);
        router.post(
            `/libraries/${libraryId}/batches/${batchId}/restore`,
            { from: 'library' },
            {
                preserveScroll: true,
                onFinish: () => {
                    restoreInFlight.current = false;
                    setRestorePending(false);
                },
            },
        );
    };

    if (notice.type === 'false_positive') {
        return (
            <div role="status" className="flex items-start gap-3 rounded-xl border border-border bg-card p-4 sm:p-5">
                <Check aria-hidden="true" className="mt-0.5 size-5 shrink-0 text-ok" />
                <div className="min-w-0 flex-1 space-y-2">
                    <h2 ref={headingRef} tabIndex={-1} className="focus-target text-[14px] font-medium leading-snug">
                        Marked as false positive. The files were not changed. This group will be skipped when Wave Twin
                        looks for duplicates.
                    </h2>
                    <Link
                        href={`/libraries/${libraryId}/false-positives`}
                        className={cn(buttonVariants({ variant: 'ghost', size: 'sm' }), '-ml-2')}
                    >
                        View false positives
                    </Link>
                </div>
                <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="Dismiss"
                    title="Dismiss"
                    onClick={onDismiss}
                    className="-mr-2 -mt-2 shrink-0"
                >
                    <X aria-hidden="true" className="size-4" />
                </Button>
            </div>
        );
    }

    if (notice.type === 'removed') {
        const count = notice.fileCount ?? 0;
        const batchId = notice.batchId;

        return (
            <div role="status" className="flex items-start gap-3 rounded-xl border border-ok/30 bg-ok-soft p-4 sm:p-5">
                <CheckCircle2 aria-hidden="true" className="mt-0.5 size-5 shrink-0 text-ok" />
                <div className="min-w-0 flex-1 space-y-1">
                    <h2 ref={headingRef} tabIndex={-1} className="focus-target text-[17px] font-semibold leading-snug">
                        Moved {countLabel(count, 'file')} to quarantine.
                    </h2>
                    <p className="text-[14px] leading-[1.5] text-foreground">
                        {formatBytes(notice.totalBytes ?? 0)} is now in this library's quarantine folder. Nothing was
                        deleted.
                    </p>
                    <div className="flex flex-wrap items-center gap-2 pt-2">
                        {batchId && (
                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                disabled={restorePending}
                                aria-busy={restorePending || undefined}
                                onClick={() => restoreBatch(batchId)}
                            >
                                {restorePending ? (
                                    <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                                ) : (
                                    <Undo2 aria-hidden="true" className="size-4" />
                                )}
                                {restorePending ? 'Restoring...' : `Restore ${countLabel(count, 'file')}`}
                            </Button>
                        )}
                        <Link
                            href={`/libraries/${libraryId}/removed`}
                            className={cn(buttonVariants({ variant: 'ghost', size: 'sm' }), '-ml-2')}
                        >
                            View Recently removed
                        </Link>
                    </div>
                </div>
                <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="Dismiss"
                    title="Dismiss"
                    onClick={onDismiss}
                    className="-mr-2 -mt-2 shrink-0"
                >
                    <X aria-hidden="true" className="size-4" />
                </Button>
            </div>
        );
    }

    if (notice.status === 'restored') {
        return (
            <div role="status" className="flex items-start gap-3 rounded-xl border border-ok/30 bg-ok-soft p-4 sm:p-5">
                <CheckCircle2 aria-hidden="true" className="mt-0.5 size-5 shrink-0 text-ok" />
                <div className="min-w-0 flex-1 space-y-1">
                    <h2 ref={headingRef} tabIndex={-1} className="focus-target text-[17px] font-semibold leading-snug">
                        Restored {countLabel(notice.fileCount ?? 0, 'file')} to{' '}
                        {(notice.fileCount ?? 0) === 1 ? 'its original folder' : 'their original folders'}.
                    </h2>
                    <div className="pt-1">
                        <Link
                            href={`/libraries/${libraryId}/removed`}
                            className={cn(buttonVariants({ variant: 'ghost', size: 'sm' }), '-ml-2')}
                        >
                            View Recently removed
                        </Link>
                    </div>
                </div>
                <Button
                    type="button"
                    variant="ghost"
                    size="icon"
                    aria-label="Dismiss"
                    title="Dismiss"
                    onClick={onDismiss}
                    className="-mr-2 -mt-2 shrink-0"
                >
                    <X aria-hidden="true" className="size-4" />
                </Button>
            </div>
        );
    }

    const { existingPaths, messages: conflictMessages } = restoreConflictDetails(
        notice.existingPaths,
        notice.conflicts,
    );
    const body =
        notice.status === 'conflict'
            ? existingPaths.length === 0 && conflictMessages.length === 0 && notice.message
                ? ensureNotMovedNotice(notice.message, 'No files were moved.')
                : 'No files were moved.'
            : ensureNotMovedNotice(notice.message, 'The files could not be restored');

    return (
        <div
            role="alert"
            className="flex items-start gap-3 rounded-xl border border-destructive/50 bg-destructive/5 p-4 sm:p-5"
        >
            <CircleAlert aria-hidden="true" className="mt-0.5 size-5 shrink-0 text-destructive" />
            <div className="min-w-0 flex-1 space-y-1">
                <h2 ref={headingRef} tabIndex={-1} className="focus-target text-[17px] font-semibold leading-snug">
                    Could not restore these files
                </h2>
                <p className="text-[14px] leading-[1.5] text-foreground">{body}</p>
                {existingPaths.length > 0 && (
                    <>
                        <p className="mt-2 font-medium text-foreground">These paths already exist:</p>
                        <ul className="mt-1 space-y-1 font-mono text-[12px] leading-[1.5] text-destructive wrap-anywhere">
                            {existingPaths.map((path, index) => (
                                <li key={`${path}-${index}`}>{path}</li>
                            ))}
                        </ul>
                        <p className="mt-2 text-muted-foreground">Move or rename those files, then try again.</p>
                    </>
                )}
                {conflictMessages.length > 0 && (
                    <>
                        <p className="mt-2 font-medium text-foreground">Conflicts:</p>
                        <ul className="mt-1 space-y-1 text-[12px] leading-[1.5] text-destructive wrap-anywhere">
                            {conflictMessages.map((message, index) => (
                                <li key={`${message}-${index}`}>{message}</li>
                            ))}
                        </ul>
                    </>
                )}
                <div className="flex flex-wrap items-center gap-2 pt-2">
                    <Link
                        href={`/libraries/${libraryId}/removed`}
                        className={cn(buttonVariants({ variant: 'ghost', size: 'sm' }), '-ml-2')}
                    >
                        View Recently removed
                    </Link>
                </div>
            </div>
            <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label="Dismiss"
                title="Dismiss"
                onClick={onDismiss}
                className="-mr-2 -mt-2 shrink-0"
            >
                <X aria-hidden="true" className="size-4" />
            </Button>
        </div>
    );
}
