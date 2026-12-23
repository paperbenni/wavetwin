import { Link } from '@inertiajs/react';
import { cn, wordmarkClass } from '@/lib/utils';

export function BrandMark({ className }: { className?: string }) {
    return (
        <svg
            viewBox="0 0 24 24"
            aria-hidden="true"
            focusable="false"
            className={cn('size-6 shrink-0 text-primary', className)}
            fill="currentColor"
        >
            <rect x="0.8" y="8.5" width="2.8" height="7" rx="1.4" />
            <rect x="5.4" y="5.5" width="2.8" height="13" rx="1.4" />
            <rect x="10.1" y="2" width="2.8" height="20" rx="1.4" />
            <rect x="14.8" y="5.5" width="2.8" height="13" rx="1.4" />
            <rect x="19.4" y="8.5" width="2.8" height="7" rx="1.4" />
        </svg>
    );
}

export function BrandLockup({ className }: { className?: string }) {
    return (
        <div className={cn('inline-flex items-center gap-2', className)}>
            <BrandMark />
            <span className={cn(wordmarkClass, 'text-foreground')}>Wave Twin</span>
        </div>
    );
}

export function BrandLink({
    showWordmark = true,
    wordmarkClassName,
    className,
}: {
    showWordmark?: boolean;
    wordmarkClassName?: string;
    className?: string;
}) {
    return (
        <Link
            href="/"
            aria-label="Wave Twin home"
            className={cn(
                'inline-flex min-h-11 min-w-11 shrink-0 items-center justify-center gap-2 rounded-lg transition-colors hover:opacity-80 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background focus-visible:outline-none',
                className,
            )}
        >
            <BrandMark />
            {showWordmark && (
                <span className={cn(wordmarkClass, 'text-foreground', wordmarkClassName ?? 'max-lg:hidden')}>
                    Wave Twin
                </span>
            )}
        </Link>
    );
}
