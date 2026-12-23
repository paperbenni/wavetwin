import { ChevronRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { cn } from '@/lib/utils';

interface DisclosureProps {
    title: ReactNode;
    children: ReactNode;
    defaultOpen?: boolean;
    className?: string;
    triggerClassName?: string;
    contentClassName?: string;
}

export function Disclosure({
    title,
    children,
    defaultOpen = false,
    className,
    triggerClassName,
    contentClassName,
}: DisclosureProps) {
    return (
        <Collapsible defaultOpen={defaultOpen} className={cn('rounded-xl border bg-card', className)}>
            <CollapsibleTrigger
                className={cn(
                    'group flex min-h-11 w-full items-center gap-2 rounded-xl px-4 py-2.5 text-left text-sm font-medium text-foreground transition-colors hover:bg-muted/50',
                    triggerClassName,
                )}
            >
                <ChevronRight
                    aria-hidden="true"
                    className="size-4 shrink-0 text-muted-foreground transition-transform group-aria-expanded:rotate-90"
                />
                <span className="min-w-0">{title}</span>
            </CollapsibleTrigger>
            <CollapsibleContent className={cn('border-t px-4 py-3 text-sm', contentClassName)}>
                {children}
            </CollapsibleContent>
        </Collapsible>
    );
}
