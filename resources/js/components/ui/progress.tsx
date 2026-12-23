'use client';

import * as React from 'react';
import { cn } from 'cn';
import { Progress as ProgressPrimitive } from 'radix-ui';

function Progress({ className, value, ...props }: React.ComponentProps<typeof ProgressPrimitive.Root>) {
    const indeterminate = value === null || value === undefined;
    const clamped = typeof value === 'number' ? Math.max(0, Math.min(100, value)) : 0;

    return (
        <ProgressPrimitive.Root
            data-slot="progress"
            value={value}
            className={cn('relative h-2 w-full overflow-hidden rounded-full bg-primary/15', className)}
            {...props}
        >
            <ProgressPrimitive.Indicator
                data-slot="progress-indicator"
                className={cn(
                    'h-full flex-1 rounded-full bg-primary',
                    indeterminate ? 'progress-indeterminate' : 'w-full transition-[transform] duration-200 ease-linear',
                )}
                style={indeterminate ? undefined : { transform: `translateX(-${100 - clamped}%)` }}
            />
        </ProgressPrimitive.Root>
    );
}

export { Progress };
