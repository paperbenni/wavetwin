import { useEffect, useRef, type ReactNode } from 'react';
import { cn } from '@/lib/utils';

export type ContainerWidth = 'home' | 'library' | 'group' | 'review' | 'narrow';

export const containerClasses: Record<ContainerWidth, string> = {
    home: 'max-w-5xl',
    library: 'max-w-5xl',
    group: 'max-w-6xl',
    review: 'max-w-5xl',
    narrow: 'max-w-3xl',
};

export const containerPadding = 'px-4 sm:px-6 lg:px-8';

export function SkipLink() {
    return (
        <a
            href="#main"
            className="sr-only focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus:z-[60] focus:inline-flex focus:h-11 focus:items-center focus:rounded-lg focus:bg-primary focus:px-4 focus:text-sm focus:font-medium focus:text-primary-foreground"
        >
            Skip to content
        </a>
    );
}

interface PageShellProps {
    header?: ReactNode;
    children: ReactNode;
    maxWidth?: ContainerWidth;
    focusHeading?: boolean;
    className?: string;
    mainClassName?: string;
}

export function PageShell({
    header,
    children,
    maxWidth = 'library',
    focusHeading = true,
    className,
    mainClassName,
}: PageShellProps) {
    const mainRef = useRef<HTMLElement>(null);
    const hasFocused = useRef(false);

    useEffect(() => {
        if (hasFocused.current) {
            return;
        }
        hasFocused.current = true;

        if (!focusHeading) {
            return;
        }

        const heading = mainRef.current?.querySelector('h1');
        if (heading instanceof HTMLElement) {
            if (!heading.hasAttribute('tabindex')) {
                heading.setAttribute('tabindex', '-1');
            }
            heading.focus({ preventScroll: true });
        }
    }, [focusHeading]);

    return (
        <div className={cn('min-h-dvh bg-background', className)}>
            <SkipLink />
            {header}
            <main
                id="main"
                ref={mainRef}
                tabIndex={-1}
                className={cn(
                    'focus-target mx-auto w-full pb-16 pt-6 sm:pt-8',
                    containerPadding,
                    containerClasses[maxWidth],
                    mainClassName,
                )}
            >
                {children}
            </main>
        </div>
    );
}
