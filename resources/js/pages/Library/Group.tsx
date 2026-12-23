import { Link, router, usePage } from '@inertiajs/react';
import { ChevronLeft, Flag, Loader2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { AudioDeckProvider } from '@/components/AudioDeck';
import { CopyCard } from '@/components/CopyCard';
import { KeeperChooser } from '@/components/KeeperChooser';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { MatchProof } from '@/components/MatchProof';
import { MessagePanel } from '@/components/Panels';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button, buttonVariants } from '@/components/ui/button';
import { countLabel, formatBytes, joinParts } from '@/lib/format';
import { groupTagline, keeperValidity, normalizePairs, tabCountsFrom } from '@/lib/group';
import { firstError, getLibraryError, isScanActive } from '@/lib/inertia';
import type { GroupDetail, GroupProps } from '@/lib/types';
import { cn } from '@/lib/utils';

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
    const initialKeeper = copies.find((copy) => copy.recommended)?.trackId ?? copies[0]?.trackId ?? 0;
    const [selectedId, setSelectedId] = useState<number>(initialKeeper);
    const [fpPending, setFpPending] = useState(false);
    const [reviewPending, setReviewPending] = useState(false);
    const fpInFlight = useRef(false);
    const reviewInFlight = useRef(false);

    useEffect(() => {
        setSelectedId(initialKeeper);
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

    const countsFallback = { ...counts };

    const subline = group
        ? joinParts([
              groupTagline(group),
              countLabel(copies.length, 'copy', 'copies'),
              `${formatBytes(group.reclaimableBytes ?? 0)} reclaimable`,
          ])
        : '';

    return (
        <PageShell
            maxWidth="group"
            header={
                <LibraryBar
                    library={library}
                    libraries={libraries}
                    authEnabled={authEnabled}
                    activeTab="duplicates"
                    counts={countsFallback}
                    scan={scan}
                    maxWidth="group"
                />
            }
        >
            {libraryError ? (
                <LibraryOpenError message={libraryError} />
            ) : !group ? (
                <MessagePanel
                    title="This group is no longer a duplicate."
                    body="The library changed since you opened this page, for example after a new scan or a false positive mark. No files were changed."
                    actions={
                        <Link href={libraryHref} className={cn(buttonVariants())}>
                            Back to library
                        </Link>
                    }
                />
            ) : (
                <div className="space-y-6 sm:space-y-8">
                    <header className="space-y-3">
                        <nav
                            aria-label="Breadcrumb"
                            className="flex items-center gap-1 text-[13px] text-muted-foreground"
                        >
                            <Link
                                href={libraryHref}
                                className="inline-flex min-h-11 items-center gap-1 rounded-lg px-1 transition-fast hover:text-foreground"
                            >
                                <ChevronLeft aria-hidden="true" className="size-4 sm:hidden" />
                                Duplicates
                            </Link>
                            <span aria-hidden="true" className="hidden sm:inline">
                                /
                            </span>
                            <span className="hidden min-w-0 truncate sm:inline" title={group.title}>
                                {group.title}
                            </span>
                        </nav>
                        <div className="flex items-start justify-between gap-3">
                            <div className="min-w-0">
                                <h1
                                    tabIndex={-1}
                                    className="focus-target break-words text-[18px] font-semibold leading-snug tracking-normal"
                                >
                                    {group.title}
                                </h1>
                                {subline && (
                                    <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">{subline}</p>
                                )}
                            </div>
                            <Button
                                type="button"
                                variant="ghost"
                                size="sm"
                                disabled={busy}
                                onClick={markFalsePositive}
                                className="hidden shrink-0 md:inline-flex"
                            >
                                {fpPending ? (
                                    <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                                ) : (
                                    <Flag aria-hidden="true" className="size-4" />
                                )}
                                {fpPending ? 'Marking...' : 'Mark as false positive'}
                            </Button>
                            <Button
                                type="button"
                                variant="ghost"
                                size="icon"
                                disabled={busy}
                                onClick={markFalsePositive}
                                aria-label="Mark as false positive"
                                title="Mark as false positive"
                                className="shrink-0 md:hidden"
                            >
                                {fpPending ? (
                                    <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                                ) : (
                                    <Flag aria-hidden="true" className="size-4" />
                                )}
                            </Button>
                        </div>
                    </header>

                    <KeeperChooser
                        copies={copies}
                        selectedId={selectedId}
                        onSelect={setSelectedId}
                        valid={validity.valid}
                        unmatched={validity.unmatched}
                        scanning={scanning}
                        pending={reviewPending || fpPending}
                        onReview={openReview}
                        serverError={serverError}
                    />

                    <section aria-labelledby="listen-heading" className="space-y-3">
                        <h2 id="listen-heading" className="text-[16px] font-semibold">
                            Listen and compare
                        </h2>
                        <AudioDeckProvider>
                            <div className="grid items-start gap-4 md:grid-cols-2 xl:grid-cols-3">
                                {copies.map((copy) => (
                                    <CopyCard
                                        key={copy.trackId}
                                        copy={copy}
                                        group={group as GroupDetail}
                                        isKeeper={copy.trackId === selectedId}
                                    />
                                ))}
                            </div>
                        </AudioDeckProvider>
                    </section>

                    <MatchProof copies={copies} pairs={pairs} busy={busy} onMarkFalsePositive={markFalsePositive} />
                </div>
            )}
        </PageShell>
    );
}
