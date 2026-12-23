import { Link, router } from '@inertiajs/react';
import { ChevronRight, CircleAlert, FolderOpen, MoreHorizontal, Plus, X } from 'lucide-react';
import { useRef, useState } from 'react';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card } from '@/components/ui/card';
import {
    Dialog,
    DialogClose,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog';
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuGroup,
    DropdownMenuItem,
    DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from '@/components/ui/empty';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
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
            <Empty className="border border-dashed">
                <EmptyHeader>
                    <EmptyMedia variant="icon">
                        <FolderOpen />
                    </EmptyMedia>
                    <EmptyTitle className="text-base">No libraries yet</EmptyTitle>
                    <EmptyDescription>
                        Add a music folder as a library to start finding duplicate copies.
                    </EmptyDescription>
                </EmptyHeader>
                <EmptyContent>
                    <Button render={<Link href="/libraries/new" />} className="h-11">
                        <Plus aria-hidden="true" data-icon="inline-start" />
                        Add library
                    </Button>
                </EmptyContent>
            </Empty>
        );
    }

    return (
        <>
            <ul className="flex flex-col gap-3">
                {libraries.map((library) => {
                    const scanned = formatScanned(library.lastScanAt);
                    const stats = `${countLabel(library.trackCount ?? 0, 'file')} · ${countLabel(library.groupCount ?? 0, 'group')} · ${formatBytes(library.reclaimableBytes ?? 0)} reclaimable`;
                    const root = library.root ?? '';

                    return (
                        <li key={library.id}>
                            <Card className="relative gap-0 py-0 transition-colors hover:bg-muted/40 focus-within:ring-2 focus-within:ring-ring">
                                <Link
                                    href={`/libraries/${library.id}`}
                                    aria-label={`Open ${library.name}`}
                                    className="block p-4 pr-14 outline-none sm:p-5 sm:pr-20"
                                >
                                    <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
                                        <div className="min-w-0">
                                            <h3 className="text-base leading-snug font-semibold break-words">
                                                {library.name}
                                            </h3>
                                            <p
                                                className="mt-0.5 truncate font-mono text-xs text-muted-foreground"
                                                title={root}
                                            >
                                                {truncateMiddle(root, 46)}
                                            </p>
                                            <p className="mt-1 text-xs leading-relaxed text-muted-foreground tabular-nums">
                                                {stats}
                                            </p>
                                            <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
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
                                        <span className="inline-flex shrink-0 items-center gap-0.5 self-start text-xs font-medium text-primary sm:self-center">
                                            Open
                                            <ChevronRight aria-hidden="true" className="size-4" />
                                        </span>
                                    </div>
                                </Link>
                                <div className="absolute top-2 right-2">
                                    <DropdownMenu>
                                        <Tooltip>
                                            <TooltipTrigger
                                                render={
                                                    <DropdownMenuTrigger
                                                        render={
                                                            <Button
                                                                type="button"
                                                                variant="ghost"
                                                                size="icon"
                                                                aria-label={`More options for ${library.name}`}
                                                                className="size-11"
                                                            />
                                                        }
                                                    />
                                                }
                                            >
                                                <MoreHorizontal aria-hidden="true" />
                                            </TooltipTrigger>
                                            <TooltipContent>More options for {library.name}</TooltipContent>
                                        </Tooltip>
                                        <DropdownMenuContent align="end">
                                            <DropdownMenuGroup>
                                                <DropdownMenuItem
                                                    onSelect={() => {
                                                        setForgetError(null);
                                                        setForgetTarget(library);
                                                    }}
                                                    className="min-h-11 px-2.5"
                                                >
                                                    Forget
                                                </DropdownMenuItem>
                                            </DropdownMenuGroup>
                                        </DropdownMenuContent>
                                    </DropdownMenu>
                                </div>
                            </Card>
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
                <DialogContent className="max-w-md" showCloseButton={false}>
                    <DialogHeader className="pr-10">
                        <DialogTitle>Forget this library?</DialogTitle>
                        <DialogDescription className="leading-relaxed">
                            This removes {forgetTarget?.name ?? 'this library'} from the list on this page. Your files
                            and anything in quarantine stay where they are. You can add the folder again at any time.
                        </DialogDescription>
                    </DialogHeader>
                    {forgetError && (
                        <Alert variant="destructive">
                            <CircleAlert aria-hidden="true" />
                            <AlertDescription>{forgetError}</AlertDescription>
                        </Alert>
                    )}
                    <DialogFooter>
                        <Button
                            type="button"
                            variant="outline"
                            disabled={forgetPending}
                            aria-busy={forgetPending || undefined}
                            onClick={confirmForget}
                            className="h-11"
                        >
                            {forgetPending && <Spinner aria-hidden="true" data-icon="inline-start" />}
                            {forgetPending ? 'Forgetting...' : 'Forget library'}
                        </Button>
                        <Button
                            type="button"
                            variant="ghost"
                            disabled={forgetPending}
                            onClick={closeDialog}
                            className="h-11"
                        >
                            Cancel
                        </Button>
                    </DialogFooter>
                    <Tooltip>
                        <TooltipTrigger
                            render={
                                <DialogClose
                                    render={
                                        <Button
                                            type="button"
                                            variant="ghost"
                                            size="icon"
                                            aria-label="Close dialog"
                                            className="absolute top-2 right-2 size-11"
                                        />
                                    }
                                />
                            }
                        >
                            <X aria-hidden="true" />
                        </TooltipTrigger>
                        <TooltipContent>Close dialog</TooltipContent>
                    </Tooltip>
                </DialogContent>
            </Dialog>
        </>
    );
}
