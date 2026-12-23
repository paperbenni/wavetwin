import { Link, router, usePage } from '@inertiajs/react';
import { Flag, RefreshCw } from 'lucide-react';
import { useRef, useState } from 'react';
import { FileRow } from '@/components/FileRow';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty';
import { Separator } from '@/components/ui/separator';
import { Spinner } from '@/components/ui/spinner';
import { formatDate, formatRatio, formatSeconds, joinParts } from '@/lib/format';
import { tabCountsFrom } from '@/lib/group';
import { getLibraryError } from '@/lib/inertia';
import type { FalsePositivePair, FalsePositivesProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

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
        <Card>
            <CardHeader>
                <CardTitle className="text-base">False positive pair</CardTitle>
                <CardDescription>Wave Twin skips this pair when it looks for duplicates.</CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                <FileRow filename={pair.filenameA} meta={pair.relativeDirA?.trim() || 'In library root'} metaMono />
                <Separator />
                <FileRow filename={pair.filenameB} meta={pair.relativeDirB?.trim() || 'In library root'} metaMono />
                <p className="text-sm leading-relaxed text-muted-foreground tabular-nums">{metrics}</p>
            </CardContent>
            <CardFooter className="justify-end">
                <Button
                    type="button"
                    variant="outline"
                    disabled={disabled}
                    aria-busy={pending || undefined}
                    onClick={onEnable}
                    className="h-11 w-full sm:w-auto"
                >
                    {pending ? (
                        <Spinner aria-hidden="true" data-icon="inline-start" />
                    ) : (
                        <RefreshCw aria-hidden="true" data-icon="inline-start" />
                    )}
                    {pending ? 'Checking...' : 'Check as duplicates again'}
                </Button>
            </CardFooter>
        </Card>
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
            maxWidth="library"
            header={
                <LibraryBar
                    library={library}
                    libraries={libraries}
                    authEnabled={authEnabled}
                    activeTab="false-positives"
                    counts={counts}
                    scan={scan}
                />
            }
        >
            {libraryError ? (
                <LibraryOpenError message={libraryError} />
            ) : (
                <div className="mx-auto flex max-w-3xl flex-col gap-6">
                    <header className="flex flex-col gap-2">
                        <h1 tabIndex={-1} className={pageTitleClass}>
                            False positives
                        </h1>
                        <p className="text-sm leading-relaxed text-muted-foreground sm:text-base">
                            Pairs marked as not duplicates. Wave Twin skips them when it looks for duplicates. No files
                            are changed.
                        </p>
                    </header>

                    {pairs.length === 0 ? (
                        <Card>
                            <CardContent>
                                <Empty className="p-0">
                                    <EmptyHeader>
                                        <EmptyMedia variant="icon">
                                            <Flag />
                                        </EmptyMedia>
                                        <EmptyTitle className="text-lg font-medium">
                                            No false positives marked.
                                        </EmptyTitle>
                                        <EmptyDescription>
                                            If files are grouped but are not really the same recording, open the group
                                            and choose Mark as false positive. They will be skipped from then on.
                                        </EmptyDescription>
                                    </EmptyHeader>
                                    <EmptyContent>
                                        <Button render={<Link href={libraryHref} />} variant="outline" className="h-11">
                                            Back to library
                                        </Button>
                                    </EmptyContent>
                                </Empty>
                            </CardContent>
                        </Card>
                    ) : (
                        <div className="flex flex-col gap-4">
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
