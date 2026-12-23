import { Link, usePage } from '@inertiajs/react';
import { toast } from '@ui-sdk/react/toast';
import { useEffect, useRef, useState } from 'react';
import { Disclosure } from '@/components/Disclosure';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { MessagePanel } from '@/components/Panels';
import { RemovedBatchCard } from '@/components/removed/RemovedBatchCard';
import { LibraryBar } from '@/components/shell/LibraryBar';
import { PageShell } from '@/components/shell/PageShell';
import { buttonVariants } from '@/components/ui/button';
import { countLabel } from '@/lib/format';
import { tabCountsFrom } from '@/lib/group';
import { getLibraryError, pickRestoreResult, useFlash } from '@/lib/inertia';
import type { RemovedProps, RestoreResult } from '@/lib/types';

export default function LibraryRemoved() {
    const page = usePage<RemovedProps>();
    const props = page.props;
    const flash = useFlash();
    const library = props.library ?? null;
    const libraryId = library?.id ?? '';
    const scan = props.scan ?? null;
    const batches = props.batches ?? [];
    const trashRoot = props.trashRoot ?? '';
    const authEnabled = Boolean(props.auth?.enabled);
    const libraries = props.libraries ?? [];
    const libraryError = getLibraryError(props as Record<string, unknown>);

    const incomingResult = pickRestoreResult(props as Record<string, unknown>, flash);
    const rawFlash = (page as unknown as { flash?: { restoreResult?: unknown } }).flash;
    const rawPropFlash = (props as Record<string, unknown>).flash as { restoreResult?: unknown } | undefined;
    const rawResult =
        rawFlash?.restoreResult ??
        (rawPropFlash && typeof rawPropFlash === 'object' ? rawPropFlash.restoreResult : undefined) ??
        (props as Record<string, unknown>).restoreResult;
    const [storedResult, setStoredResult] = useState<RestoreResult | null>(incomingResult);
    const lastHandledRaw = useRef<unknown>(undefined);

    useEffect(() => {
        if (!incomingResult || rawResult === lastHandledRaw.current) {
            return;
        }

        lastHandledRaw.current = rawResult;
        setStoredResult(incomingResult);

        if (incomingResult.status === 'restored' && !flash.toast) {
            const count = incomingResult.fileCount ?? 0;
            toast.success(
                `Restored ${countLabel(count, 'file')} to ${count === 1 ? 'its original folder' : 'their original folders'}.`,
            );
        }
    }, [incomingResult, rawResult, flash]);

    const quarantinedCount = batches.filter((batch) => (batch.state ?? 'quarantined') !== 'restored').length;
    const counts = tabCountsFrom(props as Record<string, unknown>, {
        removed: quarantinedCount,
        falsePositives: props.falsePositiveCount,
    });
    counts.removed = quarantinedCount;
    const libraryHref = libraryId ? `/libraries/${libraryId}` : '/';

    return (
        <PageShell
            maxWidth="narrow"
            header={
                <LibraryBar
                    library={library}
                    libraries={libraries}
                    authEnabled={authEnabled}
                    activeTab="removed"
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
                            Recently removed
                        </h1>
                        <p className="text-[14px] leading-relaxed text-muted-foreground sm:text-[15px]">
                            Moved files stay in the quarantine folder inside this library. Wave Twin never permanently
                            deletes audio files.
                        </p>
                    </header>

                    {batches.length === 0 ? (
                        <MessagePanel
                            as="h2"
                            titleClassName="text-[18px] font-semibold"
                            title="No files in quarantine."
                            body="When you remove extra copies, they wait here so you can restore them."
                            actions={
                                <Link href={libraryHref} className={buttonVariants({ variant: 'outline' })}>
                                    Back to library
                                </Link>
                            }
                        />
                    ) : (
                        <div className="space-y-4">
                            {batches.map((batch) => (
                                <RemovedBatchCard
                                    key={batch.id}
                                    libraryId={libraryId}
                                    batch={batch}
                                    restoreResult={storedResult}
                                    onDismissResult={() => setStoredResult(null)}
                                />
                            ))}
                        </div>
                    )}

                    <Disclosure title="How do I free up the space?" className="mt-2">
                        <p className="leading-relaxed text-muted-foreground">
                            Quarantine is the folder .wavetwin/trash inside this library. When you no longer need a
                            batch, delete its folder there yourself. Wave Twin never deletes it for you.
                        </p>
                        {trashRoot && (
                            <p className="mt-2 font-mono text-[12px] leading-[1.5] text-muted-foreground wrap-anywhere">
                                {trashRoot}
                            </p>
                        )}
                    </Disclosure>
                </div>
            )}
        </PageShell>
    );
}
