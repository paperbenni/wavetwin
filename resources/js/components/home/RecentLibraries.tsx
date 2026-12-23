import { Link, router } from '@inertiajs/react';
import { ChevronRight, Loader2, MoreHorizontal } from 'lucide-react';
import { useRef, useState } from 'react';
import { ErrorAlert, Panel } from '@/components/Panels';
import { Button } from '@/components/ui/button';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog';
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { countLabel, formatBytes, formatScanned, truncateMiddle } from '@/lib/format';
import type { LibrarySummary } from '@/lib/types';

export function RecentLibraries({ libraries }: { libraries: LibrarySummary[] }) {
    const [forgetTarget, setForgetTarget] = useState<LibrarySummary | null>(null);
    const [forgetPending, setForgetPending] = useState(false);
    const [forgetError, setForgetError] = useState<string | null>(null);
    const forgetInFlight = useRef(false);

    const confirmForget = () => {
        if (!forgetTarget || forgetInFlight.current) {
            return;
        }

        forgetInFlight.current = true;
        setForgetPending(true);
        setForgetError(null);
        router.post(
            `/libraries/${forgetTarget.id}/forget`,
            {},
            {
                preserveScroll: true,
                onSuccess: () => {
                    setForgetTarget(null);
                },
                onError: () => {
                    setForgetError('Could not forget this library. Try again.');
                },
                onFinish: () => {
                    forgetInFlight.current = false;
                    setForgetPending(false);
                },
            },
        );
    };

    const closeDialog = () => {
        if (forgetPending) {
            return;
        }
        setForgetTarget(null);
        setForgetError(null);
    };

    if (libraries.length === 0) {
        return (
            <Panel className="text-[14px] text-muted-foreground" padded>
                No libraries yet. Scan a folder to get started.
            </Panel>
        );
    }

    return (
        <>
            <ul className="space-y-3">
                {libraries.map((library) => {
                    const scanned = formatScanned(library.lastScanAt);
                    const stats = `${countLabel(library.trackCount ?? 0, 'file')} · ${countLabel(library.groupCount ?? 0, 'group')} · ${formatBytes(library.reclaimableBytes ?? 0)} reclaimable`;
                    const root = library.root ?? '';

                    return (
                        <li key={library.id}>
                            <div className="relative rounded-xl border border-border bg-card transition-fast hover:bg-accent/40 focus-within:bg-accent/40">
                                <Link
                                    href={`/libraries/${library.id}`}
                                    aria-label={`Open ${library.name}`}
                                    className="block rounded-xl p-4 pr-14 sm:p-5 sm:pr-20"
                                >
                                    <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
                                        <div className="min-w-0">
                                            <h3 className="break-words text-[16px] font-semibold leading-snug">
                                                {library.name}
                                            </h3>
                                            <p
                                                className="mt-0.5 truncate font-mono text-[13px] text-muted-foreground"
                                                title={root}
                                            >
                                                {truncateMiddle(root, 46)}
                                            </p>
                                            <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground tnum">
                                                {stats}
                                            </p>
                                            <p className="mt-0.5 text-[13px] leading-[1.45] text-muted-foreground">
                                                {scanned.title ? (
                                                    <time
                                                        dateTime={library.lastScanAt ?? undefined}
                                                        title={scanned.title}
                                                    >
                                                        {scanned.label}
                                                    </time>
                                                ) : (
                                                    scanned.label
                                                )}
                                            </p>
                                        </div>
                                        <span className="inline-flex shrink-0 items-center gap-0.5 self-start text-[13px] font-medium text-primary sm:self-center">
                                            Open
                                            <ChevronRight aria-hidden="true" className="size-4" />
                                        </span>
                                    </div>
                                </Link>
                                <div className="absolute top-2 right-2 z-10">
                                    <DropdownMenu>
                                        <DropdownMenuTrigger
                                            render={
                                                <Button
                                                    type="button"
                                                    variant="ghost"
                                                    size="icon"
                                                    aria-label={`More options for ${library.name}`}
                                                    title={`More options for ${library.name}`}
                                                />
                                            }
                                        >
                                            <MoreHorizontal aria-hidden="true" className="size-5" />
                                        </DropdownMenuTrigger>
                                        <DropdownMenuContent
                                            align="end"
                                            className="rounded-xl border-border p-1.5 shadow-lg"
                                        >
                                            <DropdownMenuItem
                                                onSelect={() => {
                                                    setForgetError(null);
                                                    setForgetTarget(library);
                                                }}
                                                className="min-h-11 rounded-lg px-2.5"
                                            >
                                                Forget
                                            </DropdownMenuItem>
                                        </DropdownMenuContent>
                                    </DropdownMenu>
                                </div>
                            </div>
                        </li>
                    );
                })}
            </ul>

            <Dialog
                open={forgetTarget !== null}
                onOpenChange={(open) => {
                    if (!open) {
                        closeDialog();
                    }
                }}
            >
                <DialogContent className="max-w-md">
                    <DialogHeader>
                        <DialogTitle>Forget this library?</DialogTitle>
                        <DialogDescription className="leading-relaxed">
                            This removes {forgetTarget?.name ?? 'this library'} from the list on this page. Your files
                            and anything in quarantine stay where they are. You can scan the folder again at any time.
                        </DialogDescription>
                    </DialogHeader>
                    {forgetError && <ErrorAlert className="rounded-lg">{forgetError}</ErrorAlert>}
                    <DialogFooter>
                        <Button
                            type="button"
                            variant="outline"
                            disabled={forgetPending}
                            aria-busy={forgetPending || undefined}
                            onClick={confirmForget}
                        >
                            {forgetPending && <Loader2 aria-hidden="true" className="size-4 animate-spin" />}
                            {forgetPending ? 'Forgetting...' : 'Forget library'}
                        </Button>
                        <Button type="button" variant="ghost" disabled={forgetPending} onClick={closeDialog}>
                            Cancel
                        </Button>
                    </DialogFooter>
                </DialogContent>
            </Dialog>
        </>
    );
}
