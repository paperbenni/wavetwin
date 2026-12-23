import { router } from '@inertiajs/react';
import { Archive, ArchiveRestore, CircleAlert, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { FileRow } from '@/components/FileRow';
import { Alert, AlertAction, AlertDescription } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { countLabel, ensureNotMovedNotice, formatBytes, formatWhenPrefix, restoreConflictDetails } from '@/lib/format';
import type { RemovedBatch, RestoreResult } from '@/lib/types';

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
        <Card>
            <CardHeader>
                <div className="flex items-start justify-between gap-3">
                    <div className="flex min-w-0 flex-col gap-1">
                        <CardTitle className="text-base">
                            {countLabel(fileCount, 'file')} · {formatBytes(batch.totalBytes ?? 0)}
                        </CardTitle>
                        <CardDescription>
                            <time dateTime={whenIso} title={when.title}>
                                <span className="sm:hidden">{when.mobile}</span>
                                <span className="hidden sm:inline">{when.desktop}</span>
                            </time>
                        </CardDescription>
                        {keeperSummary && (
                            <CardDescription className="truncate" title={keeperSummary}>
                                Kept: {keeperSummary}
                            </CardDescription>
                        )}
                    </div>
                    {restored ? (
                        <Badge variant="secondary" className="shrink-0">
                            <ArchiveRestore aria-hidden="true" data-icon="inline-start" className="text-ok" />
                            Restored
                        </Badge>
                    ) : (
                        <Badge variant="outline" className="shrink-0">
                            <Archive aria-hidden="true" data-icon="inline-start" className="text-quarantine" />
                            In quarantine
                        </Badge>
                    )}
                </div>
            </CardHeader>

            {files.length > 0 && (
                <CardContent>
                    <ul className="flex flex-col gap-3">
                        {files.map((file, index) => (
                            <li key={`${file.filename}-${index}`}>
                                <FileRow
                                    filename={file.filename}
                                    meta={file.relativeDir || undefined}
                                    trailing={formatBytes(file.sizeBytes ?? 0)}
                                />
                            </li>
                        ))}
                    </ul>
                </CardContent>
            )}

            {showError && matchingResult && (
                <CardContent>
                    <div ref={alertRef} tabIndex={-1} className="outline-none">
                        <Alert variant="destructive" className="pr-14">
                            <CircleAlert aria-hidden="true" />
                            <div className="flex min-w-0 flex-col gap-1">
                                <p className="text-sm font-medium text-foreground">Could not restore this batch</p>
                                <AlertDescription>{errorMessage}</AlertDescription>
                                {existingPaths.length > 0 && (
                                    <>
                                        <p className="mt-2 text-sm font-medium text-foreground">
                                            These paths already exist:
                                        </p>
                                        <ul className="mt-1 flex flex-col gap-1 font-mono text-xs leading-relaxed break-words">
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
                                        <ul className="mt-1 flex flex-col gap-1 text-xs leading-relaxed break-words">
                                            {conflictMessages.map((message, index) => (
                                                <li key={`${message}-${index}`}>{message}</li>
                                            ))}
                                        </ul>
                                    </>
                                )}
                            </div>
                            <AlertAction>
                                <Tooltip>
                                    <TooltipTrigger
                                        render={
                                            <Button
                                                type="button"
                                                variant="ghost"
                                                size="icon"
                                                aria-label="Dismiss"
                                                onClick={onDismissResult}
                                                className="size-11"
                                            />
                                        }
                                    >
                                        <X aria-hidden="true" />
                                    </TooltipTrigger>
                                    <TooltipContent>Dismiss</TooltipContent>
                                </Tooltip>
                            </AlertAction>
                        </Alert>
                    </div>
                </CardContent>
            )}

            {!restored && (
                <CardFooter className="justify-end">
                    <Button
                        type="button"
                        variant="outline"
                        disabled={pending}
                        aria-busy={pending || undefined}
                        onClick={restore}
                        className="h-11 w-full sm:w-auto"
                    >
                        {pending ? (
                            <Spinner aria-hidden="true" data-icon="inline-start" />
                        ) : (
                            <ArchiveRestore aria-hidden="true" data-icon="inline-start" />
                        )}
                        {pending ? 'Restoring...' : `Restore ${countLabel(fileCount, 'file')}`}
                    </Button>
                </CardFooter>
            )}
        </Card>
    );
}
