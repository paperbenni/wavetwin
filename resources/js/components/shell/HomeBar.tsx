import { Link } from '@inertiajs/react';
import { Lock } from 'lucide-react';
import { BrandLink } from '@/components/Brand';
import { containerClasses, containerPadding, type ContainerWidth } from '@/components/shell/PageShell';
import { buttonVariants } from '@/components/ui/button';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';

const LOCK_TOOLTIP = 'Lock Wave Twin. Ends this session on this device and requires the access key again.';

interface HomeBarProps {
    authEnabled?: boolean;
    maxWidth?: ContainerWidth;
}

export function LockLink({ className }: { className?: string }) {
    return (
        <Tooltip>
            <TooltipTrigger
                render={
                    <Link
                        href="/logout"
                        aria-label="Lock Wave Twin"
                        className={cn(
                            buttonVariants({ variant: 'ghost', size: 'sm' }),
                            'h-11 min-w-11 justify-center px-2.5 sm:px-3',
                            className,
                        )}
                    />
                }
            >
                <Lock aria-hidden="true" data-icon="inline-start" />
                <span className="hidden sm:inline">Lock</span>
            </TooltipTrigger>
            <TooltipContent side="bottom">{LOCK_TOOLTIP}</TooltipContent>
        </Tooltip>
    );
}

export function HomeBar({ authEnabled = false, maxWidth = 'home' }: HomeBarProps) {
    return (
        <header className="sticky top-0 z-40 border-b bg-background">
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
