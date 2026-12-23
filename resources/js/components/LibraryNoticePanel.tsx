import { Link, router } from '@inertiajs/react';
import { CheckCircle2, CircleAlert, Undo2, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { Alert, AlertAction, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { countLabel, ensureNotMovedNotice, formatBytes, restoreConflictDetails } from '@/lib/format';
import type { LibraryNotice } from '@/lib/types';

interface LibraryNoticePanelProps {
    libraryId: string;
    notice: LibraryNotice;
    signature: string;
    onDismiss: () => void;
}

function DismissButton({ onDismiss }: { onDismiss: () => void }) {
    return (
        <Tooltip>
            <TooltipTrigger
                render={
                    <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label="Dismiss"
                        onClick={onDismiss}
                        className="size-11 shrink-0"
                    />
                }
            >
                <X aria-hidden="true" />
            </TooltipTrigger>
            <TooltipContent>Dismiss</TooltipContent>
        </Tooltip>
    );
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
            <Alert role="status" className="pr-14">
                <CheckCircle2 aria-hidden="true" className="text-ok" />
                <div className="flex min-w-0 flex-col gap-2">
                    <h2 ref={headingRef} tabIndex={-1} className="text-sm leading-snug font-medium outline-none">
                        Marked as false positive. The files were not changed. This group will be skipped when Wave Twin
                        looks for duplicates.
                    </h2>
                    <div>
                        <Button
                            render={<Link href={`/libraries/${libraryId}/false-positives`} />}
                            variant="ghost"
                            size="sm"
                            className="h-11"
                        >
                            View false positives
                        </Button>
                    </div>
                </div>
                <AlertAction>
                    <DismissButton onDismiss={onDismiss} />
                </AlertAction>
            </Alert>
        );
    }

    if (notice.type === 'removed') {
        const count = notice.fileCount ?? 0;
        const batchId = notice.batchId;

        return (
            <Alert role="status" className="pr-14">
                <CheckCircle2 aria-hidden="true" className="text-ok" />
                <div className="flex min-w-0 flex-col gap-1">
                    <h2 ref={headingRef} tabIndex={-1} className="text-base leading-snug font-semibold outline-none">
                        Moved {countLabel(count, 'file')} to quarantine.
                    </h2>
                    <AlertDescription className="text-foreground">
                        {formatBytes(notice.totalBytes ?? 0)} is now in this library's quarantine folder. Nothing was
                        deleted.
                    </AlertDescription>
                    <div className="flex flex-wrap items-center gap-2 pt-2">
                        {batchId && (
                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                disabled={restorePending}
                                aria-busy={restorePending || undefined}
                                onClick={() => restoreBatch(batchId)}
                                className="h-11"
                            >
                                {restorePending ? (
                                    <Spinner aria-hidden="true" data-icon="inline-start" />
                                ) : (
                                    <Undo2 aria-hidden="true" data-icon="inline-start" />
                                )}
                                {restorePending ? 'Restoring...' : `Restore ${countLabel(count, 'file')}`}
                            </Button>
                        )}
                        <Button
                            render={<Link href={`/libraries/${libraryId}/removed`} />}
                            variant="ghost"
                            size="sm"
                            className="h-11"
                        >
                            View Recently removed
                        </Button>
                    </div>
                </div>
                <AlertAction>
                    <DismissButton onDismiss={onDismiss} />
                </AlertAction>
            </Alert>
        );
    }

    if (notice.status === 'restored') {
        return (
            <Alert role="status" className="pr-14">
                <CheckCircle2 aria-hidden="true" className="text-ok" />
                <div className="flex min-w-0 flex-col gap-1">
                    <h2 ref={headingRef} tabIndex={-1} className="text-base leading-snug font-semibold outline-none">
                        Restored {countLabel(notice.fileCount ?? 0, 'file')} to{' '}
                        {(notice.fileCount ?? 0) === 1 ? 'its original folder' : 'their original folders'}.
                    </h2>
                    <div className="pt-1">
                        <Button
                            render={<Link href={`/libraries/${libraryId}/removed`} />}
                            variant="ghost"
                            size="sm"
                            className="h-11"
                        >
                            View Recently removed
                        </Button>
                    </div>
                </div>
                <AlertAction>
                    <DismissButton onDismiss={onDismiss} />
                </AlertAction>
            </Alert>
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
        <Alert variant="destructive" role="alert" className="pr-14">
            <CircleAlert aria-hidden="true" />
            <div className="flex min-w-0 flex-col gap-1">
                <h2 ref={headingRef} tabIndex={-1} className="text-base leading-snug font-semibold outline-none">
                    Could not restore these files
                </h2>
                <AlertDescription className="text-foreground">{body}</AlertDescription>
                {existingPaths.length > 0 && (
                    <>
                        <p className="mt-2 text-sm font-medium text-foreground">These paths already exist:</p>
                        <ul className="mt-1 flex flex-col gap-1 font-mono text-xs leading-relaxed break-words text-destructive">
                            {existingPaths.map((path, index) => (
                                <li key={`${path}-${index}`}>{path}</li>
                            ))}
                        </ul>
                        <p className="mt-2 text-sm text-muted-foreground">
                            Move or rename those files, then try again.
                        </p>
                    </>
                )}
                {conflictMessages.length > 0 && (
                    <>
                        <p className="mt-2 text-sm font-medium text-foreground">Conflicts:</p>
                        <ul className="mt-1 flex flex-col gap-1 text-xs leading-relaxed break-words text-destructive">
                            {conflictMessages.map((message, index) => (
                                <li key={`${message}-${index}`}>{message}</li>
                            ))}
                        </ul>
                    </>
                )}
                <div className="flex flex-wrap items-center gap-2 pt-2">
                    <Button
                        render={<Link href={`/libraries/${libraryId}/removed`} />}
                        variant="ghost"
                        size="sm"
                        className="h-11"
                    >
                        View Recently removed
                    </Button>
                </div>
            </div>
            <AlertAction>
                <DismissButton onDismiss={onDismiss} />
            </AlertAction>
        </Alert>
    );
}
