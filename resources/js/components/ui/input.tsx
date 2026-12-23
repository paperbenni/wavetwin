import * as InputPrimitive from '@ui-sdk/react/input';
import * as React from 'react';

import { cn } from '@/lib/utils';

function Input({
    className,
    type,
    ...props
}: Omit<React.ComponentProps<typeof InputPrimitive.Input>, 'className'> & {
    className?: string;
}) {
    return (
        <InputPrimitive.Input
            type={type}
            className={cn(
                'border-input file:text-foreground placeholder:text-muted-foreground selection:bg-primary selection:text-primary-foreground flex h-11 w-full min-w-0 rounded-lg border bg-card px-3 py-2 text-base transition-fast outline-none file:inline-flex file:h-7 file:border-0 file:bg-transparent file:text-sm file:font-medium disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50 sm:text-sm',
                'focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background',
                'aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40',
                className,
            )}
            {...props}
        />
    );
}

export { Input };
