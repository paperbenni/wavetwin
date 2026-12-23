import { Link, router, usePage } from '@inertiajs/react';
import { useEffect, useRef, useState } from 'react';
import { Disclosure } from '@/components/Disclosure';
import { GroupRow } from '@/components/GroupRow';
import { LibraryNoticePanel } from '@/components/LibraryNoticePanel';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { MessagePanel } from '@/components/Panels';
import { PlanBand } from '@/components/PlanBand';
import { ScanAgainButton } from '@/components/ScanAgainButton';
import { ScanPanel } from '@/components/ScanPanel';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { buttonVariants } from '@/components/ui/button';
import { countLabel, formatBytes, formatScanned } from '@/lib/format';
import { tabCountsFrom } from '@/lib/group';
import { getLibraryError, isScanActive, isScanTerminal, noticeSignature, pickNotice, useFlash } from '@/lib/inertia';
import type { LibraryIndexProps, LibraryNotice, ScanState } from '@/lib/types';
import { cn } from '@/lib/utils';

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
                    maxWidth="library"
                />
            }
        >
            {libraryError ? (
                <LibraryOpenError message={libraryError} />
            ) : (
                <div className="space-y-6 sm:space-y-8">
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
                            <h1 tabIndex={-1} className="page-title focus-target break-words">
                                {library?.name || 'Library'}
                            </h1>
                            <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">
                                {library?.root && (
                                    <span className="break-all font-mono" title={library.root}>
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

                    <section
                        aria-label="Library summary"
                        className="grid grid-cols-3 divide-x divide-border rounded-xl border border-border bg-card"
                    >
                        <div className="min-w-0 px-2.5 py-3 sm:px-5 sm:py-4">
                            <div className="text-[19px] font-semibold leading-tight tnum sm:text-[24px]">
                                {audioFiles}
                            </div>
                            <div className="mt-0.5 text-[12px] leading-[1.35] text-muted-foreground sm:text-[13px]">
                                Audio files
                            </div>
                        </div>
                        <div className="min-w-0 px-2.5 py-3 sm:px-5 sm:py-4">
                            <div className="text-[19px] font-semibold leading-tight tnum sm:text-[24px]">
                                {groupCount}
                            </div>
                            <div className="mt-0.5 text-[12px] leading-[1.35] text-muted-foreground sm:text-[13px]">
                                Duplicate groups
                            </div>
                        </div>
                        <div className="min-w-0 px-2.5 py-3 sm:px-5 sm:py-4">
                            <div className="text-[19px] font-semibold leading-tight tnum sm:text-[24px]">
                                {formatBytes(reclaimableBytes)}
                            </div>
                            <div className="mt-0.5 text-[12px] leading-[1.35] text-muted-foreground sm:text-[13px]">
                                Reclaimable space
                            </div>
                        </div>
                    </section>

                    {scan && <ScanPanel libraryId={libraryId} scan={scan as ScanState} />}

                    {failedFiles.length > 0 && (
                        <Disclosure title={`${countLabel(failedFiles.length, 'file')} could not be read`}>
                            <p className="text-muted-foreground">
                                These files are skipped when looking for duplicates.
                            </p>
                            <ul className="mt-2 divide-y divide-border">
                                {failedFiles.map((file, index) => (
                                    <li
                                        key={`${file.id ?? file.path}-${index}`}
                                        className="space-y-0.5 py-2.5 first:pt-0 last:pb-0"
                                    >
                                        <div className="font-medium text-foreground">{file.filename}</div>
                                        <div className="font-mono text-[12px] text-muted-foreground wrap-anywhere">
                                            {file.path}
                                        </div>
                                        <div className="text-[13px] text-destructive wrap-anywhere">{file.error}</div>
                                    </li>
                                ))}
                            </ul>
                        </Disclosure>
                    )}

                    {warnings.length > 0 && (
                        <Disclosure title={`Folder warnings (${warnings.length})`}>
                            <ul className="space-y-1.5 text-muted-foreground wrap-anywhere">
                                {warnings.map((warning, index) => (
                                    <li key={index}>{warning}</li>
                                ))}
                            </ul>
                        </Disclosure>
                    )}

                    {recoveryWarnings.length > 0 && (
                        <Disclosure title={`Recovery warnings (${recoveryWarnings.length})`}>
                            <ul className="space-y-1.5 text-muted-foreground wrap-anywhere">
                                {recoveryWarnings.map((warning, index) => (
                                    <li key={index}>{warning}</li>
                                ))}
                            </ul>
                        </Disclosure>
                    )}

                    {showResultsWhileScanning && (
                        <p className="text-[13px] text-muted-foreground">
                            Showing results from the last scan until this one finishes.
                        </p>
                    )}

                    {!scanActive && (eligibility.eligibleGroups ?? 0) > 0 && libraryId && (
                        <PlanBand libraryId={libraryId} eligibility={eligibility} />
                    )}

                    {groups.length > 0 && (
                        <section aria-labelledby="duplicate-groups-heading" className="space-y-3">
                            <div className="flex flex-wrap items-baseline justify-between gap-2">
                                <h2 id="duplicate-groups-heading" className="text-[16px] font-semibold">
                                    Duplicate groups
                                </h2>
                                <span className="text-[13px] text-muted-foreground">Largest savings first</span>
                            </div>
                            <div className="space-y-3 sm:space-y-4">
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
                        <MessagePanel
                            as="h2"
                            titleClassName="text-[18px] font-semibold"
                            title="No duplicates found."
                            body={
                                <>
                                    <p>
                                        All {countLabel(audioFiles, 'audio file')} in this folder{' '}
                                        {audioFiles === 1 ? 'sounds' : 'sound'} distinct.
                                    </p>
                                    {failedNote}
                                </>
                            }
                            actions={
                                <ScanAgainButton
                                    libraryId={libraryId}
                                    scan={scan}
                                    size="default"
                                    className="w-full sm:w-auto"
                                />
                            }
                        />
                    )}

                    {groups.length === 0 && showEmptyState && audioFiles === 0 && (
                        <MessagePanel
                            as="h2"
                            titleClassName="text-[18px] font-semibold"
                            title="No audio files in this folder yet."
                            body={
                                <>
                                    <p>Add music to this folder, then scan again.</p>
                                    {failedNote}
                                </>
                            }
                            actions={
                                <>
                                    <ScanAgainButton
                                        libraryId={libraryId}
                                        scan={scan}
                                        size="default"
                                        className="w-full sm:w-auto"
                                    />
                                    <Link
                                        href="/"
                                        className={cn(buttonVariants({ variant: 'ghost' }), 'w-full sm:w-auto')}
                                    >
                                        Choose another folder
                                    </Link>
                                </>
                            }
                        />
                    )}

                    {groups.length === 0 && showResultsWhileScanning && audioFiles > 0 && (
                        <MessagePanel
                            as="h2"
                            titleClassName="text-[18px] font-semibold"
                            title="No duplicates found."
                            body={
                                <>
                                    <p>
                                        All {countLabel(audioFiles, 'audio file')} in this folder{' '}
                                        {audioFiles === 1 ? 'sounds' : 'sound'} distinct.
                                    </p>
                                    {failedNote}
                                </>
                            }
                            actions={
                                <ScanAgainButton
                                    libraryId={libraryId}
                                    scan={scan}
                                    size="default"
                                    className="w-full sm:w-auto"
                                />
                            }
                        />
                    )}
                </div>
            )}
        </PageShell>
    );
}
