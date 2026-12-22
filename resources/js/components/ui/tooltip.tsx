import * as TooltipPrimitive from '@ui-sdk/react/tooltip';
import * as React from 'react';

import { cn } from '@/lib/utils';

function Tooltip({ delay = 0, ...props }: React.ComponentProps<typeof TooltipPrimitive.Tooltip>) {
    return <TooltipPrimitive.Tooltip delay={delay} {...props} />;
}

const TooltipTrigger = TooltipPrimitive.TooltipTrigger;

function TooltipContent({
    className,
    sideOffset = 4,
    children,
    ...props
}: Omit<React.ComponentProps<typeof TooltipPrimitive.TooltipContent>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
}) {
    return (
        <TooltipPrimitive.TooltipContent
            // The gap is measured from the content's edge, past the 10px arrow.
            sideOffset={sideOffset + 10}
            className={cn(
                'bg-primary text-primary-foreground animate-in fade-in-0 zoom-in-95 data-closed:animate-out data-closed:fill-mode-forwards data-closed:fade-out-0 data-closed:zoom-out-95 data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 z-50 max-w-sm rounded-md px-3 py-1.5 text-xs',
                className,
            )}
            {...props}
        >
            {children}
            <TooltipPrimitive.TooltipArrow className="bg-primary fill-primary z-50 size-2.5 rotate-45 rounded-[2px] data-[side=bottom]:bottom-full data-[side=bottom]:translate-y-[calc(50%_+_2px)] data-[side=left]:left-full data-[side=left]:translate-x-[calc(-50%_-_2px)] data-[side=right]:right-full data-[side=right]:translate-x-[calc(50%_+_2px)] data-[side=top]:top-full data-[side=top]:translate-y-[calc(-50%_-_2px)]" />
        </TooltipPrimitive.TooltipContent>
    );
}

export { Tooltip, TooltipTrigger, TooltipContent };
