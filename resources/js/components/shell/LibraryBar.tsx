import { Link, router } from '@inertiajs/react';
import { Check, ChevronDown, Folder, FolderPlus, Lock, Menu, X } from 'lucide-react';
import { useState } from 'react';
import { BrandLink } from '@/components/Brand';
import { ScanAgainButton } from '@/components/ScanAgainButton';
import { LockLink } from '@/components/shell/HomeBar';
import { containerClasses, containerPadding } from '@/components/shell/PageShell';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuGroup,
    DropdownMenuItem,
    DropdownMenuLabel,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Separator } from '@/components/ui/separator';
import {
    Sheet,
    SheetClose,
    SheetContent,
    SheetDescription,
    SheetHeader,
    SheetTitle,
    SheetTrigger,
} from '@/components/ui/sheet';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import type { LibraryRef, LibrarySummary, LibraryTab, ScanState } from '@/lib/types';
import { cn } from '@/lib/utils';

export type TabCounts = {
    duplicates?: number;
    falsePositives?: number;
    removed?: number;
};

interface LibraryBarProps {
    library?: LibraryRef | null;
    libraries?: LibrarySummary[];
    authEnabled?: boolean;
    activeTab: LibraryTab;
    counts?: TabCounts;
    scan?: ScanState | null;
}

function LibrarySwitcher({
    library,
    libraries,
    compact = false,
}: {
    library?: LibraryRef | null;
    libraries: LibrarySummary[];
    compact?: boolean;
}) {
    const currentId = library?.id;

    return (
        <DropdownMenu>
            <DropdownMenuTrigger
                render={
                    <Button
                        type="button"
                        variant="ghost"
                        className={cn('h-11 justify-start gap-2 px-2.5', compact ? 'min-w-0 flex-1' : 'max-w-[280px]')}
                    />
                }
            >
                {!compact && <Folder aria-hidden="true" data-icon="inline-start" />}
                <span className="truncate">{library?.name || 'Library'}</span>
                <ChevronDown aria-hidden="true" data-icon="inline-end" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-[min(22rem,calc(100vw-2rem))]">
                {libraries.length > 0 && (
                    <>
                        <DropdownMenuGroup>
                            <DropdownMenuLabel className="text-xs text-muted-foreground">Libraries</DropdownMenuLabel>
                            {libraries.map((item) => (
                                <DropdownMenuItem
                                    key={item.id}
                                    onSelect={() => {
                                        if (item.id !== currentId) {
                                            router.visit(`/libraries/${item.id}`);
                                        }
                                    }}
                                    className="min-h-11 items-start gap-2 px-2.5 py-2"
                                >
                                    <div className="min-w-0 flex-1">
                                        <div className="flex items-center gap-2">
                                            <span className="truncate font-medium">{item.name}</span>
                                            {item.id === currentId && (
                                                <>
                                                    <Check aria-hidden="true" className="text-primary" />
                                                    <span className="sr-only">Current library</span>
                                                </>
                                            )}
                                        </div>
                                        <div
                                            className="truncate font-mono text-xs text-muted-foreground"
                                            title={item.root}
                                        >
                                            {item.root}
                                        </div>
                                    </div>
                                </DropdownMenuItem>
                            ))}
                        </DropdownMenuGroup>
                        <DropdownMenuSeparator />
                    </>
                )}
                <DropdownMenuGroup>
                    <DropdownMenuItem onSelect={() => router.visit('/libraries/new')} className="min-h-11 gap-2 px-2.5">
                        <FolderPlus aria-hidden="true" />
                        Add library
                    </DropdownMenuItem>
                    <DropdownMenuItem onSelect={() => router.visit('/')} className="min-h-11 gap-2 px-2.5">
                        <Folder aria-hidden="true" />
                        All libraries
                    </DropdownMenuItem>
                </DropdownMenuGroup>
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

export function LibraryBar({
    library,
    libraries = [],
    authEnabled = false,
    activeTab,
    counts = {},
    scan,
}: LibraryBarProps) {
    const [sheetOpen, setSheetOpen] = useState(false);
    const id = library?.id ?? '';
    const base = `/libraries/${id}`;

    const tabs: Array<{ key: LibraryTab; label: string; href: string; count?: number }> = [
        { key: 'duplicates', label: 'Duplicates', href: base, count: counts.duplicates },
        {
            key: 'false-positives',
            label: 'False positives',
            href: `${base}/false-positives`,
            count: counts.falsePositives,
        },
        { key: 'removed', label: 'Recently removed', href: `${base}/removed`, count: counts.removed },
    ];

    return (
        <header className="sticky top-0 z-40 bg-background">
            <div className="border-b">
                <div
                    className={cn(
                        'mx-auto hidden h-16 w-full items-center gap-3 lg:flex',
                        containerPadding,
                        containerClasses.library,
                    )}
                >
                    <BrandLink />
                    <Separator orientation="vertical" className="h-6" />
                    <LibrarySwitcher library={library} libraries={libraries} />
                    {authEnabled && (
                        <div className="ml-auto">
                            <LockLink className="px-3" />
                        </div>
                    )}
                </div>
                <div
                    className={cn(
                        'mx-auto flex h-14 w-full items-center gap-1 lg:hidden',
                        containerPadding,
                        containerClasses.library,
                    )}
                >
                    <BrandLink showWordmark={false} />
                    <LibrarySwitcher library={library} libraries={libraries} compact />
                    <Sheet open={sheetOpen} onOpenChange={setSheetOpen}>
                        <Tooltip>
                            <TooltipTrigger
                                render={
                                    <SheetTrigger
                                        render={
                                            <Button
                                                type="button"
                                                variant="ghost"
                                                size="icon"
                                                aria-label="Menu"
                                                className="size-11 shrink-0"
                                            />
                                        }
                                    />
                                }
                            >
                                <Menu aria-hidden="true" />
                            </TooltipTrigger>
                            <TooltipContent>Menu</TooltipContent>
                        </Tooltip>
                        <SheetContent side="right" showCloseButton={false} className="gap-0 p-0">
                            <SheetHeader className="border-b px-4 py-3 pr-16">
                                <SheetTitle>Menu</SheetTitle>
                                <SheetDescription className="sr-only">
                                    Recent libraries, scan controls and lock
                                </SheetDescription>
                            </SheetHeader>
                            <Tooltip>
                                <TooltipTrigger
                                    render={
                                        <SheetClose
                                            render={
                                                <Button
                                                    type="button"
                                                    variant="ghost"
                                                    size="icon"
                                                    aria-label="Close menu"
                                                    className="absolute top-3 right-3 size-11"
                                                />
                                            }
                                        />
                                    }
                                >
                                    <X aria-hidden="true" />
                                </TooltipTrigger>
                                <TooltipContent>Close menu</TooltipContent>
                            </Tooltip>
                            <div className="flex flex-1 flex-col gap-4 overflow-y-auto p-4">
                                <section aria-labelledby="sheet-recent-libraries" className="flex flex-col gap-1">
                                    <h2
                                        id="sheet-recent-libraries"
                                        className="px-2 pb-1 text-xs font-medium text-muted-foreground"
                                    >
                                        Recent libraries
                                    </h2>
                                    {libraries.length > 0 ? (
                                        <ul className="flex flex-col gap-1">
                                            {libraries.map((item) => (
                                                <li key={item.id}>
                                                    <Button
                                                        type="button"
                                                        variant="ghost"
                                                        onClick={() => {
                                                            setSheetOpen(false);
                                                            if (item.id !== id) {
                                                                router.visit(`/libraries/${item.id}`);
                                                            }
                                                        }}
                                                        className="h-auto min-h-11 w-full justify-start items-start gap-2 px-2 py-2 text-left whitespace-normal"
                                                    >
                                                        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                                                            <span className="truncate text-sm font-medium">
                                                                {item.name}
                                                            </span>
                                                            <span
                                                                className="truncate font-mono text-xs font-normal text-muted-foreground"
                                                                title={item.root}
                                                            >
                                                                {item.root}
                                                            </span>
                                                        </span>
                                                        {item.id === id && (
                                                            <>
                                                                <Check aria-hidden="true" className="text-primary" />
                                                                <span className="sr-only">Current library</span>
                                                            </>
                                                        )}
                                                    </Button>
                                                </li>
                                            ))}
                                        </ul>
                                    ) : (
                                        <p className="px-2 py-2 text-sm text-muted-foreground">
                                            No libraries yet. Add a music folder to get started.
                                        </p>
                                    )}
                                </section>
                                <Separator />
                                <nav aria-label="Library actions" className="flex flex-col gap-1">
                                    <Button
                                        variant="ghost"
                                        onClick={() => setSheetOpen(false)}
                                        render={<Link href="/libraries/new" />}
                                        className="h-11 w-full justify-start gap-2 px-2"
                                    >
                                        <FolderPlus aria-hidden="true" data-icon="inline-start" />
                                        Add library
                                    </Button>
                                    <Button
                                        variant="ghost"
                                        onClick={() => setSheetOpen(false)}
                                        render={<Link href="/" />}
                                        className="h-11 w-full justify-start gap-2 px-2"
                                    >
                                        <Folder aria-hidden="true" data-icon="inline-start" />
                                        All libraries
                                    </Button>
                                </nav>
                                {id && (
                                    <>
                                        <Separator />
                                        <ScanAgainButton
                                            libraryId={id}
                                            scan={scan}
                                            fullWidth
                                            onDone={() => setSheetOpen(false)}
                                        />
                                    </>
                                )}
                                {authEnabled && (
                                    <>
                                        <Separator />
                                        <div className="flex flex-col gap-1.5">
                                            <Button
                                                variant="ghost"
                                                onClick={() => setSheetOpen(false)}
                                                render={<Link href="/logout" />}
                                                className="h-11 w-full justify-start gap-2 px-2"
                                            >
                                                <Lock aria-hidden="true" data-icon="inline-start" />
                                                Lock
                                            </Button>
                                            <p className="px-2 text-xs leading-relaxed text-muted-foreground">
                                                Ends this session. You will need the access key again.
                                            </p>
                                        </div>
                                    </>
                                )}
                            </div>
                        </SheetContent>
                    </Sheet>
                </div>
            </div>
            <div className="border-b">
                <div
                    className={cn(
                        'mx-auto flex h-11 w-full items-center gap-4',
                        containerPadding,
                        containerClasses.library,
                    )}
                >
                    <nav
                        aria-label="Library sections"
                        className="no-scrollbar flex min-w-0 flex-1 items-center gap-5 overflow-x-auto sm:gap-7"
                    >
                        {tabs.map((tab) => {
                            const active = tab.key === activeTab;
                            return (
                                <Link
                                    key={tab.key}
                                    href={tab.href}
                                    aria-current={active ? 'page' : undefined}
                                    className={cn(
                                        'relative inline-flex h-11 shrink-0 items-center gap-1.5 rounded-none text-sm font-medium whitespace-nowrap transition-colors',
                                        active
                                            ? 'text-foreground after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-primary'
                                            : 'text-muted-foreground hover:text-foreground',
                                    )}
                                >
                                    <span>{tab.label}</span>
                                    {typeof tab.count === 'number' && (
                                        <Badge
                                            variant="secondary"
                                            className="min-w-6 justify-center px-1.5 tabular-nums"
                                        >
                                            {tab.count}
                                        </Badge>
                                    )}
                                </Link>
                            );
                        })}
                    </nav>
                    {id && (
                        <div className="hidden w-32 shrink-0 lg:block">
                            <ScanAgainButton libraryId={id} scan={scan} className="w-full" />
                        </div>
                    )}
                </div>
            </div>
        </header>
    );
}
