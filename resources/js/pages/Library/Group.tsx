import { Link, router, usePage } from '@inertiajs/react';
import { ChevronLeft, Flag, FlagOff } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { ComparisonPlayer } from '@/components/group/ComparisonPlayer';
import { ComparisonTable } from '@/components/group/ComparisonTable';
import { QualityBreakdown } from '@/components/group/QualityBreakdown';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { MatchProof } from '@/components/MatchProof';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia } from '@/components/ui/empty';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { useComparisonAudio } from '@/hooks/use-comparison-audio';
import { countLabel, formatBytes, joinParts } from '@/lib/format';
import { groupTagline, keeperValidity, normalizePairs, tabCountsFrom } from '@/lib/group';
import { firstError, getLibraryError, isScanActive } from '@/lib/inertia';
import type { GroupProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

export default function LibraryGroup() {
    const page = usePage<GroupProps>();
    const props = page.props;
    const library = props.library ?? null;
    const scan = props.scan ?? null;
    const group = props.group ?? null;
    const authEnabled = Boolean(props.auth?.enabled);
    const libraries = props.libraries ?? [];
    const errors = props.errors ?? {};
    const libraryError = getLibraryError(props as Record<string, unknown>);
    const scanning = isScanActive(scan);
    const libraryHref = library?.id ? `/libraries/${library.id}` : '/';

    const copies = group?.copies ?? [];
    const pairs = normalizePairs(group, props.pairwise);
    const initialRecommended = copies.find((copy) => copy.recommended)?.trackId ?? copies[0]?.trackId ?? 0;
    const [selectedId, setSelectedId] = useState<number>(initialRecommended);
    const [activeListenId, setActiveListenId] = useState<number>(initialRecommended);
    const audio = useComparisonAudio({
        copies,
        activeId: activeListenId,
        onActiveChange: setActiveListenId,
        resetKey: group?.id,
    });
    const [fpPending, setFpPending] = useState(false);
    const [reviewPending, setReviewPending] = useState(false);
    const fpInFlight = useRef(false);
    const reviewInFlight = useRef(false);

    useEffect(() => {
        setSelectedId(initialRecommended);
        setActiveListenId(initialRecommended);
        // Reset only when the opened group changes.
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [group?.id]);

    const validity = keeperValidity(copies, pairs, selectedId);
    const busy = fpPending || reviewPending || scanning;
    const serverError = firstError(errors, 'keeper_track_id') ?? firstError(errors, 'group');

    const counts = tabCountsFrom(props as Record<string, unknown>, {
        falsePositives: props.falsePositiveCount,
        removed: props.batchCount ?? props.removedCount,
    });

    const markFalsePositive = () => {
        if (!group || !library?.id || busy || fpInFlight.current) {
            return;
        }

        fpInFlight.current = true;
        setFpPending(true);
        router.post(
            `/libraries/${library.id}/groups/${group.id}/false-positive`,
            {},
            {
                preserveScroll: true,
                onFinish: () => {
                    fpInFlight.current = false;
                    setFpPending(false);
                },
            },
        );
    };

    const openReview = () => {
        if (
            !group ||
            !library?.id ||
            !validity.valid ||
            scanning ||
            reviewPending ||
            fpPending ||
            reviewInFlight.current
        ) {
            return;
        }

        reviewInFlight.current = true;
        setReviewPending(true);
        router.post(
            `/libraries/${library.id}/groups/${group.id}/plans`,
            { keeper_track_id: selectedId },
            {
                preserveScroll: true,
                onFinish: () => {
                    reviewInFlight.current = false;
                    setReviewPending(false);
                },
            },
        );
    };

    const subline = group
        ? joinParts([
              groupTagline(group),
              countLabel(copies.length, 'copy', 'copies'),
              `${formatBytes(group.reclaimableBytes ?? 0)} reclaimable`,
          ])
        : '';

    return (
        <PageShell
            maxWidth="library"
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
            ) : !group ? (
                <Card className="mx-auto max-w-xl">
                    <Empty>
                        <EmptyHeader>
                            <EmptyMedia variant="icon">
                                <FlagOff />
                            </EmptyMedia>
                            <h1 tabIndex={-1} className={pageTitleClass}>
                                This group is no longer a duplicate.
                            </h1>
                            <EmptyDescription>
                                The library changed since you opened this page, for example after a new scan or a false
                                positive mark. No files were changed.
                            </EmptyDescription>
                        </EmptyHeader>
                        <EmptyContent>
                            <Button render={<Link href={libraryHref} />} className="h-11">
                                Back to library
                            </Button>
                        </EmptyContent>
                    </Empty>
                </Card>
            ) : (
                <div className="flex flex-col gap-6 sm:gap-8">
                    <header className="flex flex-col gap-3">
                        <nav aria-label="Breadcrumb">
                            <Link
                                href={libraryHref}
                                className="inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground transition-colors hover:text-foreground"
                            >
                                <ChevronLeft aria-hidden="true" className="size-4 sm:hidden" />
                                Duplicates
                            </Link>
                        </nav>
                        <div className="flex items-start justify-between gap-3">
                            <div className="min-w-0">
                                <h1
                                    tabIndex={-1}
                                    className="text-xl leading-snug font-semibold tracking-tight break-words outline-none"
                                >
                                    {group.title}
                                </h1>
                                {subline && <p className="mt-1 text-sm text-muted-foreground">{subline}</p>}
                            </div>
                            <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                disabled={busy}
                                onClick={markFalsePositive}
                                className="hidden h-11 shrink-0 md:inline-flex"
                            >
                                {fpPending ? (
                                    <Spinner aria-hidden="true" data-icon="inline-start" />
                                ) : (
                                    <Flag aria-hidden="true" data-icon="inline-start" />
                                )}
                                {fpPending ? 'Marking...' : 'Mark as false positive'}
                            </Button>
                            <Tooltip>
                                <TooltipTrigger
                                    render={
                                        <Button
                                            type="button"
                                            variant="ghost"
                                            size="icon"
                                            disabled={busy}
                                            onClick={markFalsePositive}
                                            aria-label="Mark as false positive"
                                            className="size-11 shrink-0 md:hidden"
                                        />
                                    }
                                >
                                    {fpPending ? <Spinner aria-hidden="true" /> : <Flag aria-hidden="true" />}
                                </TooltipTrigger>
                                <TooltipContent>Mark as false positive</TooltipContent>
                            </Tooltip>
                        </div>
                    </header>

                    <ComparisonTable
                        copies={copies}
                        selectedId={selectedId}
                        onSelect={setSelectedId}
                        activeListenId={activeListenId}
                        playing={audio.playing}
                        onToggleCopy={audio.toggleCopy}
                        valid={validity.valid}
                        unmatched={validity.unmatched}
                        scanning={scanning}
                        pending={reviewPending || fpPending}
                        onReview={openReview}
                        serverError={serverError}
                    />

                    <ComparisonPlayer audio={audio} />

                    <QualityBreakdown copies={copies} />

                    <MatchProof copies={copies} pairs={pairs} />
                </div>
            )}
        </PageShell>
    );
}
