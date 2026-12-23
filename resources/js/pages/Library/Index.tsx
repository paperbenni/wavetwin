import { Link, router, usePage } from '@inertiajs/react';
import { CheckCircle2, FolderOpen } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { Disclosure } from '@/components/Disclosure';
import { FileRow } from '@/components/FileRow';
import { GroupRow } from '@/components/GroupRow';
import { LibraryNoticePanel } from '@/components/LibraryNoticePanel';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { PlanBand } from '@/components/PlanBand';
import { ScanAgainButton } from '@/components/ScanAgainButton';
import { ScanPanel } from '@/components/ScanPanel';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty';
import { countLabel, formatBytes, formatScanned } from '@/lib/format';
import { tabCountsFrom } from '@/lib/group';
import { getLibraryError, isScanActive, isScanTerminal, noticeSignature, pickNotice, useFlash } from '@/lib/inertia';
import type { LibraryIndexProps, LibraryNotice, ScanState } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

const ACTIVE_POLL_MS = 1500;

export default function LibraryIndex() {
    const page = usePage<LibraryIndexProps>();
    const props = page.props;
    const flash = useFlash();
    const library = props.library ?? null;
    const libraryId = library?.id ?? '';
    const scan = props.scan ?? null;
    const overview = props.overview ?? {};
    const groups = props.groups ?? [];
    const eligibility = props.eligibility ?? {};
    const failedFiles = props.failedFiles ?? [];
    const warnings = props.warnings ?? [];
    const recoveryWarnings = props.recoveryWarnings ?? [];
    const authEnabled = Boolean(props.auth?.enabled);
    const libraries = props.libraries ?? [];
    const libraryError = getLibraryError(props as Record<string, unknown>);

    const scanActive = isScanActive(scan);
    const scanPhase = scan?.phase;

    // Keep a server-issued notice visible across partial polling reloads.
    const incomingNotice = pickNotice(props as Record<string, unknown>, flash);
    const incomingSignature = noticeSignature(incomingNotice);
    const [storedNotice, setStoredNotice] = useState<LibraryNotice | null>(incomingNotice);
    const [storedSignature, setStoredSignature] = useState(incomingSignature);

    useEffect(() => {
        if (incomingNotice && incomingSignature !== storedSignature) {
            setStoredNotice(incomingNotice);
            setStoredSignature(incomingSignature);
        }
    }, [incomingNotice, incomingSignature, storedSignature]);

    // Poll the scan prop while a scan runs; do a full prop reload when it ends.
    const previousActive = useRef(scanActive);
    const pollInFlight = useRef(false);

    useEffect(() => {
        const wasActive = previousActive.current;

        if (wasActive && !scanActive && isScanTerminal(scan)) {
            previousActive.current = false;
            router.reload();
            return;
        }

        previousActive.current = scanActive;
    }, [scanActive, scan]);

    useEffect(() => {
        if (!scanActive || !libraryId) {
            return;
        }

        const poll = () => {
            if (document.hidden || pollInFlight.current) {
                return;
            }

            pollInFlight.current = true;
            router.reload({
                only: ['scan'],
                onFinish: () => {
                    pollInFlight.current = false;
                },
            });
        };

        const intervalId = window.setInterval(poll, ACTIVE_POLL_MS);
        const onVisibility = () => {
            if (!document.hidden) {
                poll();
            }
        };

        document.addEventListener('visibilitychange', onVisibility);
        return () => {
            window.clearInterval(intervalId);
            document.removeEventListener('visibilitychange', onVisibility);
        };
    }, [scanActive, libraryId]);

    const hasNotice = storedNotice !== null;
    const audioFiles = overview.audioFiles ?? 0;
    const groupCount = overview.groupCount ?? groups.length;
    const reclaimableBytes = overview.reclaimableBytes ?? 0;
    const hasCompletedScan = Boolean(library?.lastScanAt);
    const hasPriorResults = hasCompletedScan && (audioFiles > 0 || groupCount > 0 || groups.length > 0);
    const scanned = formatScanned(library?.lastScanAt);

    const counts = tabCountsFrom(props as Record<string, unknown>, {
        duplicates: groupCount,
        falsePositives: props.falsePositiveCount,
        removed: props.batchCount ?? props.removedCount ?? props.quarantinedCount,
    });

    const failedNote = failedFiles.length > 0 ? <p>Some files could not be read, so they were not compared.</p> : null;

    const showEmptyState = !scanActive && scanPhase !== 'failed';
    const showResultsWhileScanning = scanActive && hasPriorResults;

    return (
        <PageShell
            maxWidth="library"
            focusHeading={!hasNotice}
            header={
                <LibraryBar
                    library={library}
                    libraries={libraries}
                    authEnabled={authEnabled}
                    activeTab="duplicates"
                    counts={counts}
                    scan={scan}
                />
            }
        >
            {libraryError ? (
                <LibraryOpenError message={libraryError} />
            ) : (
                <div className="flex flex-col gap-6 sm:gap-8">
                    {storedNotice && libraryId && (
                        <LibraryNoticePanel
                            libraryId={libraryId}
                            notice={storedNotice}
                            signature={storedSignature}
                            onDismiss={() => setStoredNotice(null)}
                        />
                    )}

                    <header className="flex items-start justify-between gap-3">
                        <div className="min-w-0">
                            <h1 tabIndex={-1} className={`${pageTitleClass} break-words`}>
                                {library?.name || 'Library'}
                            </h1>
                            <p className="mt-1 text-sm leading-relaxed text-muted-foreground">
                                {library?.root && (
                                    <span className="font-mono break-all" title={library.root}>
                                        {library.root}
                                    </span>
                                )}
                                {library?.root && ' · '}
                                {scanActive ? (
                                    'Scanning now'
                                ) : scanned.title ? (
                                    <time dateTime={library?.lastScanAt ?? undefined} title={scanned.title}>
                                        {scanned.label}
                                    </time>
                                ) : (
                                    scanned.label
                                )}
                            </p>
                        </div>
                        {libraryId && (
                            <ScanAgainButton
                                libraryId={libraryId}
                                scan={scan}
                                iconOnlyOnMobile
                                className="shrink-0 lg:hidden"
                            />
                        )}
                    </header>

                    <section aria-label="Library summary">
                        <Card className="gap-0 py-0">
                            <CardContent className="grid grid-cols-3 divide-x px-0">
                                <div className="flex min-w-0 flex-col gap-0.5 px-3 py-4 sm:px-5">
                                    <span className="text-lg leading-tight font-semibold tabular-nums sm:text-2xl">
                                        {audioFiles}
                                    </span>
                                    <span className="text-xs leading-snug text-muted-foreground sm:text-sm">
                                        Audio files
                                    </span>
                                </div>
                                <div className="flex min-w-0 flex-col gap-0.5 px-3 py-4 sm:px-5">
                                    <span className="text-lg leading-tight font-semibold tabular-nums sm:text-2xl">
                                        {groupCount}
                                    </span>
                                    <span className="text-xs leading-snug text-muted-foreground sm:text-sm">
                                        Duplicate groups
                                    </span>
                                </div>
                                <div className="flex min-w-0 flex-col gap-0.5 px-3 py-4 sm:px-5">
                                    <span className="text-lg leading-tight font-semibold tabular-nums sm:text-2xl">
                                        {formatBytes(reclaimableBytes)}
                                    </span>
                                    <span className="text-xs leading-snug text-muted-foreground sm:text-sm">
                                        Reclaimable space
                                    </span>
                                </div>
                            </CardContent>
                        </Card>
                    </section>

                    {scan && <ScanPanel libraryId={libraryId} scan={scan as ScanState} />}

                    {failedFiles.length > 0 && (
                        <Disclosure title={`${countLabel(failedFiles.length, 'file')} could not be read`}>
                            <p className="text-muted-foreground">
                                These files are skipped when looking for duplicates.
                            </p>
                            <ul className="mt-3 flex flex-col gap-3">
                                {failedFiles.map((file, index) => (
                                    <li key={`${file.id ?? file.path}-${index}`} className="flex flex-col gap-1">
                                        <FileRow filename={file.filename} secondaryMeta={file.path} />
                                        <p className="pl-13 text-sm break-words text-destructive">{file.error}</p>
                                    </li>
                                ))}
                            </ul>
                        </Disclosure>
                    )}

                    {warnings.length > 0 && (
                        <Disclosure title={`Folder warnings (${warnings.length})`}>
                            <ul className="flex flex-col gap-2 text-muted-foreground">
                                {warnings.map((warning, index) => (
                                    <li key={index} className="break-words">
                                        {warning}
                                    </li>
                                ))}
                            </ul>
                        </Disclosure>
                    )}

                    {recoveryWarnings.length > 0 && (
                        <Disclosure title={`Recovery warnings (${recoveryWarnings.length})`}>
                            <ul className="flex flex-col gap-2 text-muted-foreground">
                                {recoveryWarnings.map((warning, index) => (
                                    <li key={index} className="break-words">
                                        {warning}
                                    </li>
                                ))}
                            </ul>
                        </Disclosure>
                    )}

                    {showResultsWhileScanning && (
                        <p className="text-sm text-muted-foreground">
                            Showing results from the last scan until this one finishes.
                        </p>
                    )}

                    {!scanActive && (eligibility.eligibleGroups ?? 0) > 0 && libraryId && (
                        <PlanBand libraryId={libraryId} eligibility={eligibility} />
                    )}

                    {groups.length > 0 && (
                        <section aria-labelledby="duplicate-groups-heading" className="flex flex-col gap-3">
                            <div className="flex flex-wrap items-baseline justify-between gap-2">
                                <h2 id="duplicate-groups-heading" className="text-base font-semibold">
                                    Duplicate groups
                                </h2>
                                <span className="text-sm text-muted-foreground">Largest savings first</span>
                            </div>
                            <div className="flex flex-col gap-3 sm:gap-4">
                                {groups.map((group) => (
                                    <GroupRow
                                        key={group.id}
                                        libraryId={libraryId}
                                        group={group}
                                        interactive={!scanActive}
                                    />
                                ))}
                            </div>
                        </section>
                    )}

                    {groups.length === 0 && showEmptyState && audioFiles > 0 && (
                        <Card>
                            <CardContent>
                                <Empty className="p-0">
                                    <EmptyHeader>
                                        <EmptyMedia variant="icon">
                                            <CheckCircle2 />
                                        </EmptyMedia>
                                        <EmptyTitle className="text-lg font-medium">No duplicates found.</EmptyTitle>
                                        <EmptyDescription>
                                            <p>
                                                All {countLabel(audioFiles, 'audio file')} in this folder{' '}
                                                {audioFiles === 1 ? 'sounds' : 'sound'} distinct.
                                            </p>
                                            {failedNote}
                                        </EmptyDescription>
                                    </EmptyHeader>
                                    <EmptyContent>
                                        <ScanAgainButton libraryId={libraryId} scan={scan} size="default" />
                                    </EmptyContent>
                                </Empty>
                            </CardContent>
                        </Card>
                    )}

                    {groups.length === 0 && showEmptyState && audioFiles === 0 && (
                        <Card>
                            <CardContent>
                                <Empty className="p-0">
                                    <EmptyHeader>
                                        <EmptyMedia variant="icon">
                                            <FolderOpen />
                                        </EmptyMedia>
                                        <EmptyTitle className="text-lg font-medium">
                                            No audio files in this folder yet.
                                        </EmptyTitle>
                                        <EmptyDescription>
                                            <p>Add music to this folder, then scan again.</p>
                                            {failedNote}
                                        </EmptyDescription>
                                    </EmptyHeader>
                                    <EmptyContent>
                                        <ScanAgainButton libraryId={libraryId} scan={scan} size="default" />
                                        <Button render={<Link href="/" />} variant="ghost" className="h-11">
                                            Go to libraries
                                        </Button>
                                    </EmptyContent>
                                </Empty>
                            </CardContent>
                        </Card>
                    )}

                    {groups.length === 0 && showResultsWhileScanning && audioFiles > 0 && (
                        <Card>
                            <CardContent>
                                <Empty className="p-0">
                                    <EmptyHeader>
                                        <EmptyMedia variant="icon">
                                            <CheckCircle2 />
                                        </EmptyMedia>
                                        <EmptyTitle className="text-lg font-medium">No duplicates found.</EmptyTitle>
                                        <EmptyDescription>
                                            <p>
                                                All {countLabel(audioFiles, 'audio file')} in this folder{' '}
                                                {audioFiles === 1 ? 'sounds' : 'sound'} distinct.
                                            </p>
                                            {failedNote}
                                        </EmptyDescription>
                                    </EmptyHeader>
                                    <EmptyContent>
                                        <ScanAgainButton libraryId={libraryId} scan={scan} size="default" />
                                    </EmptyContent>
                                </Empty>
                            </CardContent>
                        </Card>
                    )}
                </div>
            )}
        </PageShell>
    );
}
