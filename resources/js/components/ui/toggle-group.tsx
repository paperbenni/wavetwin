import * as ToggleGroupPrimitive from '@ui-sdk/react/toggle';
import { type VariantProps } from 'class-variance-authority';
import * as React from 'react';

import { toggleVariants } from '@/components/ui/toggle';
import { cn } from '@/lib/utils';

const ToggleGroupContext = React.createContext<VariantProps<typeof toggleVariants>>({
    size: 'default',
    variant: 'default',
});

function ToggleGroup({
    className,
    variant,
    size,
    children,
    ...props
}: Omit<React.ComponentProps<typeof ToggleGroupPrimitive.ToggleGroup>, 'className' | 'children'> &
    VariantProps<typeof toggleVariants> & {
        className?: string;
        children?: React.ReactNode;
    }) {
    return (
        <ToggleGroupPrimitive.ToggleGroup
            data-variant={variant}
            data-size={size}
            className={cn(
                'group/toggle-group flex items-center rounded-md data-[variant=outline]:shadow-xs',
                className,
            )}
            {...props}
        >
            <ToggleGroupContext.Provider value={{ variant, size }}>{children}</ToggleGroupContext.Provider>
        </ToggleGroupPrimitive.ToggleGroup>
    );
}

function ToggleGroupItem({
    className,
    children,
    variant,
    size,
    ...props
}: Omit<React.ComponentProps<typeof ToggleGroupPrimitive.Toggle>, 'className' | 'children'> &
    VariantProps<typeof toggleVariants> & {
        className?: string;
        children?: React.ReactNode;
    }) {
    const context = React.useContext(ToggleGroupContext);

    return (
        <ToggleGroupPrimitive.Toggle
            data-variant={context.variant || variant}
            data-size={context.size || size}
            className={cn(
                toggleVariants({
                    variant: context.variant || variant,
                    size: context.size || size,
                }),
                'min-w-0 shrink-0 rounded-none shadow-none first:rounded-l-md last:rounded-r-md focus:z-10 focus-visible:z-10 data-[variant=outline]:border-l-0 data-[variant=outline]:first:border-l',
                className,
            )}
            {...props}
        >
            {children}
        </ToggleGroupPrimitive.Toggle>
    );
}

export { ToggleGroup, ToggleGroupItem };
