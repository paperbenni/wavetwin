import { Link } from '@inertiajs/react';
import { X } from 'lucide-react';
import { BrandLink } from '@/components/Brand';
import { containerClasses, containerPadding, type ContainerWidth } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import { Separator } from '@/components/ui/separator';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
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
        <header className="sticky top-0 z-40 border-b bg-background">
            <div
                className={cn(
                    'mx-auto flex h-14 w-full items-center gap-3 lg:h-16',
                    containerPadding,
                    containerClasses[maxWidth],
                )}
            >
                <BrandLink />
                <Separator orientation="vertical" className="hidden h-6 lg:block" />
                <p className="min-w-0 flex-1 truncate text-sm text-foreground">
                    <span className="font-medium">Review removal</span>
                    <span className="hidden text-muted-foreground lg:inline"> · {library?.name || 'Library'}</span>
                </p>
                {busy ? (
                    <>
                        <Button type="button" variant="ghost" size="sm" disabled className="hidden h-11 lg:inline-flex">
                            Cancel
                        </Button>
                        <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            disabled
                            aria-label="Cancel and return to library"
                            className="size-11 lg:hidden"
                        >
                            <X aria-hidden="true" />
                        </Button>
                    </>
                ) : (
                    <>
                        <Button
                            render={<Link href={libraryHref} />}
                            variant="ghost"
                            size="sm"
                            className="hidden h-11 lg:inline-flex"
                        >
                            Cancel
                        </Button>
                        <Tooltip>
                            <TooltipTrigger
                                render={
                                    <Button
                                        render={<Link href={libraryHref} />}
                                        variant="ghost"
                                        size="icon"
                                        aria-label="Cancel and return to library"
                                        className="size-11 lg:hidden"
                                    />
                                }
                            >
                                <X aria-hidden="true" />
                            </TooltipTrigger>
                            <TooltipContent>Cancel and return to library</TooltipContent>
                        </Tooltip>
                    </>
                )}
            </div>
        </header>
    );
}
