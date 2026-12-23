import { Link, router, usePage } from '@inertiajs/react';
import { Loader2, RefreshCw } from 'lucide-react';
import { useRef, useState } from 'react';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { MessagePanel, Panel } from '@/components/Panels';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button, buttonVariants } from '@/components/ui/button';
import { formatDate, formatRatio, formatSeconds, joinParts } from '@/lib/format';
import { tabCountsFrom } from '@/lib/group';
import { getLibraryError } from '@/lib/inertia';
import type { FalsePositivePair, FalsePositivesProps } from '@/lib/types';

function PairCard({
    pair,
    pending,
    disabled,
    onEnable,
}: {
    pair: FalsePositivePair;
    pending: boolean;
    disabled: boolean;
    onEnable: () => void;
}) {
    const metrics = joinParts([
        `${formatRatio(pair.ratio ?? 0)} similar`,
        `${formatSeconds(pair.durationDiffSec ?? 0)} apart`,
        pair.markedAt ? `marked ${formatDate(pair.markedAt)}` : null,
    ]);

    return (
        <Panel className="gap-4 sm:flex-row sm:items-end sm:justify-between">
            <div className="min-w-0 flex-1 space-y-3">
                <div className="space-y-3">
                    <div className="min-w-0">
                        <div className="break-words text-[14px] font-medium leading-snug">{pair.filenameA}</div>
                        <div className="mt-0.5 break-words font-mono text-[12px] text-muted-foreground">
                            {pair.relativeDirA?.trim() || 'In library root'}
                        </div>
                    </div>
                    <div className="min-w-0">
                        <div className="break-words text-[14px] font-medium leading-snug">{pair.filenameB}</div>
                        <div className="mt-0.5 break-words font-mono text-[12px] text-muted-foreground">
                            {pair.relativeDirB?.trim() || 'In library root'}
                        </div>
                    </div>
                </div>
                <p className="text-[13px] leading-[1.45] text-muted-foreground tnum">{metrics}</p>
            </div>
            <Button
                type="button"
                variant="outline"
                disabled={disabled}
                aria-busy={pending || undefined}
                onClick={onEnable}
                className="w-full shrink-0 sm:w-auto"
            >
                {pending ? (
                    <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                ) : (
                    <RefreshCw aria-hidden="true" className="size-4" />
                )}
                {pending ? 'Checking...' : 'Check as duplicates again'}
            </Button>
        </Panel>
    );
}

export default function LibraryFalsePositives() {
    const page = usePage<FalsePositivesProps>();
    const props = page.props;
    const library = props.library ?? null;
    const libraryId = library?.id ?? '';
    const scan = props.scan ?? null;
    const pairs = props.pairs ?? [];
    const authEnabled = Boolean(props.auth?.enabled);
    const libraries = props.libraries ?? [];
    const libraryError = getLibraryError(props as Record<string, unknown>);

    const [pendingPair, setPendingPair] = useState<string | null>(null);
    const inFlight = useRef(false);

    const counts = tabCountsFrom(props as Record<string, unknown>, {
        falsePositives: pairs.length,
        removed: props.batchCount ?? props.removedCount,
    });
    counts.falsePositives = pairs.length;

    const libraryHref = libraryId ? `/libraries/${libraryId}` : '/';

    const enablePair = (pair: FalsePositivePair) => {
        if (!libraryId || inFlight.current) {
            return;
        }

        inFlight.current = true;
        setPendingPair(pair.pair);
        router.post(
            `/libraries/${libraryId}/false-positives/${encodeURIComponent(pair.pair)}/enable`,
            {},
            {
                preserveScroll: true,
                onFinish: () => {
                    inFlight.current = false;
                    setPendingPair(null);
                },
            },
        );
    };

    return (
        <PageShell
            maxWidth="narrow"
            header={
                <LibraryBar
                    library={library}
                    libraries={libraries}
                    authEnabled={authEnabled}
                    activeTab="false-positives"
                    counts={counts}
                    scan={scan}
                    maxWidth="narrow"
                />
            }
        >
            {libraryError ? (
                <LibraryOpenError message={libraryError} />
            ) : (
                <div className="space-y-6">
                    <header className="space-y-2">
                        <h1 tabIndex={-1} className="page-title focus-target">
                            False positives
                        </h1>
                        <p className="text-[14px] leading-relaxed text-muted-foreground sm:text-[15px]">
                            Pairs marked as not duplicates. Wave Twin skips them when it looks for duplicates. No files
                            are changed.
                        </p>
                    </header>

                    {pairs.length === 0 ? (
                        <MessagePanel
                            as="h2"
                            titleClassName="text-[18px] font-semibold"
                            title="No false positives marked."
                            body="If files are grouped but are not really the same recording, open the group and choose Mark as false positive. They will be skipped from then on."
                            actions={
                                <Link href={libraryHref} className={buttonVariants({ variant: 'outline' })}>
                                    Back to library
                                </Link>
                            }
                        />
                    ) : (
                        <div className="space-y-4">
                            {pairs.map((pair) => (
                                <PairCard
                                    key={pair.pair}
                                    pair={pair}
                                    pending={pendingPair === pair.pair}
                                    disabled={pendingPair !== null}
                                    onEnable={() => enablePair(pair)}
                                />
                            ))}
                        </div>
                    )}
                </div>
            )}
        </PageShell>
    );
}
