import { Link } from '@inertiajs/react';
import { X } from 'lucide-react';
import { BrandLink } from '@/components/Brand';
import { containerClasses, containerPadding, type ContainerWidth } from '@/components/shell/PageShell';
import { Button, buttonVariants } from '@/components/ui/button';
import type { LibraryRef } from '@/lib/types';
import { cn } from '@/lib/utils';

interface ReviewBarProps {
    library?: LibraryRef | null;
    busy?: boolean;
    maxWidth?: ContainerWidth;
}

export function ReviewBar({ library, busy = false, maxWidth = 'review' }: ReviewBarProps) {
    const libraryHref = library?.id ? `/libraries/${library.id}` : '/';

    return (
        <header className="sticky top-0 z-40 border-b border-border bg-background">
            <div
                className={cn(
                    'mx-auto flex h-14 w-full items-center gap-3 lg:h-16',
                    containerPadding,
                    containerClasses[maxWidth],
                )}
            >
                <BrandLink />
                <span aria-hidden="true" className="hidden h-6 w-px bg-border lg:block" />
                <p className="min-w-0 flex-1 truncate text-[14px] text-foreground">
                    <span className="font-medium">Review removal</span>
                    <span className="hidden text-muted-foreground lg:inline"> · {library?.name || 'Library'}</span>
                </p>
                {busy ? (
                    <>
                        <Button type="button" variant="ghost" size="sm" disabled className="hidden lg:inline-flex">
                            Cancel
                        </Button>
                        <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            disabled
                            aria-label="Cancel and return to library"
                            title="Cancel and return to library"
                            className="lg:hidden"
                        >
                            <X aria-hidden="true" className="size-5" />
                        </Button>
                    </>
                ) : (
                    <>
                        <Link
                            href={libraryHref}
                            className={cn(buttonVariants({ variant: 'ghost', size: 'sm' }), 'hidden lg:inline-flex')}
                        >
                            Cancel
                        </Link>
                        <Link
                            href={libraryHref}
                            aria-label="Cancel and return to library"
                            title="Cancel and return to library"
                            className={cn(buttonVariants({ variant: 'ghost', size: 'icon' }), 'lg:hidden')}
                        >
                            <X aria-hidden="true" className="size-5" />
                        </Link>
                    </>
                )}
            </div>
        </header>
    );
}
