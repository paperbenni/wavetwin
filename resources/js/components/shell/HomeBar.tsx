import { Link } from '@inertiajs/react';
import { Lock } from 'lucide-react';
import { BrandLink } from '@/components/Brand';
import { containerClasses, containerPadding, type ContainerWidth } from '@/components/shell/PageShell';
import { buttonVariants } from '@/components/ui/button';
import { cn } from '@/lib/utils';

interface HomeBarProps {
    authEnabled?: boolean;
    maxWidth?: ContainerWidth;
}

export function LockLink({ className }: { className?: string }) {
    return (
        <Link
            href="/logout"
            aria-label="Lock"
            title="Lock"
            className={cn(buttonVariants({ variant: 'ghost', size: 'sm' }), 'w-11 px-0 sm:w-auto sm:px-3', className)}
        >
            <Lock aria-hidden="true" className="size-4" />
            <span className="hidden sm:inline">Lock</span>
        </Link>
    );
}

export function HomeBar({ authEnabled = false, maxWidth = 'home' }: HomeBarProps) {
    return (
        <header className="sticky top-0 z-40 border-b border-border bg-background">
            <div
                className={cn(
                    'mx-auto flex h-14 w-full items-center justify-between gap-3 lg:h-16',
                    containerPadding,
                    containerClasses[maxWidth],
                )}
            >
                <BrandLink wordmarkClassName="inline" />
                {authEnabled && <LockLink />}
            </div>
        </header>
    );
}
