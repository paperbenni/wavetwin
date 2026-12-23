import { Link, router } from '@inertiajs/react';
import { Check, ChevronDown, Folder, Lock, Menu } from 'lucide-react';
import { useState } from 'react';
import { BrandLink } from '@/components/Brand';
import { ScanAgainButton } from '@/components/ScanAgainButton';
import { LockLink } from '@/components/shell/HomeBar';
import { containerClasses, containerPadding, type ContainerWidth } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import {
    DropdownMenu,
    DropdownMenuContent,
    DropdownMenuItem,
    DropdownMenuSeparator,
    DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Separator } from '@/components/ui/separator';
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, SheetTrigger } from '@/components/ui/sheet';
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
    maxWidth?: ContainerWidth;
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
                        className={cn(
                            'h-11 justify-start gap-2 px-2.5 text-[14px] font-medium',
                            compact ? 'min-w-0 flex-1' : 'max-w-[280px]',
                        )}
                    />
                }
            >
                {!compact && <Folder aria-hidden="true" className="size-4 text-muted-foreground" />}
                <span className="truncate">{library?.name || 'Library'}</span>
                <ChevronDown aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
            </DropdownMenuTrigger>
            <DropdownMenuContent
                align="start"
                className="w-[min(22rem,calc(100vw-2rem))] rounded-xl border-border p-1.5 shadow-lg"
            >
                {libraries.map((item) => (
                    <DropdownMenuItem
                        key={item.id}
                        onSelect={() => {
                            if (item.id !== currentId) {
                                router.visit(`/libraries/${item.id}`);
                            }
                        }}
                        className="min-h-11 items-start gap-2 rounded-lg px-2.5 py-2"
                    >
                        <div className="min-w-0 flex-1">
                            <div className="flex items-center gap-2">
                                <span className="truncate font-medium">{item.name}</span>
                                {item.id === currentId && (
                                    <>
                                        <Check aria-hidden="true" className="size-4 shrink-0 text-primary" />
                                        <span className="sr-only">Current library</span>
                                    </>
                                )}
                            </div>
                            <div className="truncate font-mono text-[12px] text-muted-foreground" title={item.root}>
                                {item.root}
                            </div>
                        </div>
                    </DropdownMenuItem>
                ))}
                {libraries.length > 0 && <DropdownMenuSeparator />}
                <DropdownMenuItem onSelect={() => router.visit('/')} className="min-h-11 rounded-lg px-2.5">
                    <Folder aria-hidden="true" className="size-4 text-muted-foreground" />
                    Scan another folder
                </DropdownMenuItem>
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
    maxWidth = 'library',
}: LibraryBarProps) {
    const [sheetOpen, setSheetOpen] = useState(false);
    const id = library?.id ?? '';
    const base = `/libraries/${id}`;

    const closeAndVisit = (href: string) => {
        setSheetOpen(false);
        router.visit(href);
    };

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
            <div className="border-b border-border">
                <div
                    className={cn(
                        'mx-auto hidden h-16 w-full items-center gap-3 lg:flex',
                        containerPadding,
                        containerClasses[maxWidth],
                    )}
                >
                    <BrandLink />
                    <span aria-hidden="true" className="h-6 w-px bg-border" />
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
                        containerClasses[maxWidth],
                    )}
                >
                    <BrandLink showWordmark={false} />
                    <LibrarySwitcher library={library} libraries={libraries} compact />
                    <Sheet open={sheetOpen} onOpenChange={setSheetOpen} side="right">
                        <SheetTrigger
                            render={
                                <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon"
                                    aria-label="Menu"
                                    title="Menu"
                                    className="shrink-0"
                                />
                            }
                        >
                            <Menu aria-hidden="true" className="size-5" />
                        </SheetTrigger>
                        <SheetContent className="gap-0 p-0">
                            <SheetHeader className="border-b border-border px-4 py-3 pr-14">
                                <SheetTitle className="text-[15px]">Menu</SheetTitle>
                                <SheetDescription className="sr-only">
                                    Recent libraries, scan controls and lock
                                </SheetDescription>
                            </SheetHeader>
                            <div className="flex-1 overflow-y-auto p-4">
                                <section aria-labelledby="sheet-recent-libraries">
                                    <h2
                                        id="sheet-recent-libraries"
                                        className="px-2 pb-1 text-[13px] font-medium text-muted-foreground"
                                    >
                                        Recent libraries
                                    </h2>
                                    {libraries.length > 0 ? (
                                        <ul className="space-y-1">
                                            {libraries.map((item) => (
                                                <li key={item.id}>
                                                    <button
                                                        type="button"
                                                        onClick={() => {
                                                            setSheetOpen(false);
                                                            if (item.id !== id) {
                                                                router.visit(`/libraries/${item.id}`);
                                                            }
                                                        }}
                                                        className="flex min-h-11 w-full items-start gap-2 rounded-lg px-2 py-2 text-left transition-fast hover:bg-accent"
                                                    >
                                                        <div className="min-w-0 flex-1">
                                                            <div className="truncate text-sm font-medium">
                                                                {item.name}
                                                            </div>
                                                            <div
                                                                className="truncate font-mono text-[12px] text-muted-foreground"
                                                                title={item.root}
                                                            >
                                                                {item.root}
                                                            </div>
                                                        </div>
                                                        {item.id === id && (
                                                            <>
                                                                <Check
                                                                    aria-hidden="true"
                                                                    className="mt-0.5 size-4 shrink-0 text-primary"
                                                                />
                                                                <span className="sr-only">Current library</span>
                                                            </>
                                                        )}
                                                    </button>
                                                </li>
                                            ))}
                                        </ul>
                                    ) : (
                                        <p className="px-2 py-2 text-[13px] text-muted-foreground">
                                            No libraries yet. Scan a folder to get started.
                                        </p>
                                    )}
                                </section>
                                <Separator className="my-4" />
                                <button
                                    type="button"
                                    onClick={() => closeAndVisit('/')}
                                    className="flex min-h-11 w-full items-center gap-2 rounded-lg px-2 text-left text-sm font-medium transition-fast hover:bg-accent"
                                >
                                    <Folder aria-hidden="true" className="size-4 text-muted-foreground" />
                                    Scan another folder
                                </button>
                                <Separator className="my-4" />
                                {id && (
                                    <ScanAgainButton
                                        libraryId={id}
                                        scan={scan}
                                        fullWidth
                                        onDone={() => setSheetOpen(false)}
                                    />
                                )}
                                {authEnabled && (
                                    <>
                                        <Separator className="my-4" />
                                        <button
                                            type="button"
                                            onClick={() => closeAndVisit('/logout')}
                                            className="flex min-h-11 w-full items-center gap-2 rounded-lg px-2 text-left text-sm font-medium transition-fast hover:bg-accent"
                                        >
                                            <Lock aria-hidden="true" className="size-4 text-muted-foreground" />
                                            Lock
                                        </button>
                                    </>
                                )}
                            </div>
                        </SheetContent>
                    </Sheet>
                </div>
            </div>
            <div className="border-b border-border">
                <div
                    className={cn(
                        'mx-auto flex h-11 w-full items-center gap-4',
                        containerPadding,
                        containerClasses[maxWidth],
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
                                        'relative inline-flex h-11 shrink-0 items-center whitespace-nowrap text-[14px] transition-fast',
                                        active
                                            ? 'font-medium text-foreground after:absolute after:inset-x-0 after:bottom-0 after:h-0.5 after:bg-primary'
                                            : 'text-muted-foreground hover:text-foreground',
                                    )}
                                >
                                    <span>{tab.label}</span>
                                    {typeof tab.count === 'number' && (
                                        <span className="ml-1 text-muted-foreground tnum">({tab.count})</span>
                                    )}
                                </Link>
                            );
                        })}
                    </nav>
                    {id && <ScanAgainButton libraryId={id} scan={scan} className="hidden shrink-0 lg:inline-flex" />}
                </div>
            </div>
        </header>
    );
}
