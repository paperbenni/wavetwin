import * as MenuPrimitive from '@ui-sdk/react/menu';
import { CheckIcon, ChevronRightIcon, CircleIcon } from 'lucide-react';
import * as React from 'react';

import { cn } from '@/lib/utils';

const DropdownMenu = MenuPrimitive.Menu;

const DropdownMenuTrigger = MenuPrimitive.MenuTrigger;

function DropdownMenuContent({
    className,
    sideOffset = 4,
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuContent>, 'className'> & {
    className?: string;
}) {
    return (
        <MenuPrimitive.MenuContent
            sideOffset={sideOffset}
            className={cn(
                'bg-popover text-popover-foreground data-open:animate-in data-closed:animate-out data-closed:fill-mode-forwards data-closed:fade-out-0 data-open:fade-in-0 data-closed:zoom-out-95 data-open:zoom-in-95 data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 z-50 min-w-[8rem] overflow-hidden rounded-md border p-1 shadow-md',
                className,
            )}
            {...props}
        />
    );
}

function DropdownMenuGroup({ ...props }: React.ComponentProps<typeof MenuPrimitive.MenuGroup>) {
    return <MenuPrimitive.MenuGroup {...props} />;
}

function DropdownMenuItem({
    className,
    inset,
    variant = 'default',
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuItem>, 'className'> & {
    className?: string;
    inset?: boolean;
    variant?: 'default' | 'destructive';
}) {
    return (
        <MenuPrimitive.MenuItem
            data-inset={inset}
            data-variant={variant}
            className={cn(
                "data-highlighted:bg-accent data-highlighted:text-accent-foreground data-[variant=destructive]:text-destructive-foreground data-[variant=destructive]:data-highlighted:bg-destructive/10 dark:data-[variant=destructive]:data-highlighted:bg-destructive/40 data-[variant=destructive]:data-highlighted:text-destructive-foreground data-[variant=destructive]:*:[svg]:!text-destructive-foreground [&_svg:not([class*='text-'])]:text-muted-foreground relative flex cursor-default items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-hidden select-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50 data-[inset]:pl-8 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
                className,
            )}
            {...props}
        />
    );
}

function DropdownMenuCheckboxItem({
    className,
    children,
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuCheckboxItem>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
}) {
    return (
        <MenuPrimitive.MenuCheckboxItem
            className={cn(
                "data-highlighted:bg-accent data-highlighted:text-accent-foreground relative flex cursor-default items-center gap-2 rounded-sm py-1.5 pr-2 pl-8 text-sm outline-hidden select-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
                className,
            )}
            {...props}
        >
            <span className="pointer-events-none absolute left-2 flex size-3.5 items-center justify-center">
                <MenuPrimitive.MenuItemIndicator>
                    <CheckIcon className="size-4" />
                </MenuPrimitive.MenuItemIndicator>
            </span>
            {children}
        </MenuPrimitive.MenuCheckboxItem>
    );
}

function DropdownMenuRadioGroup({ ...props }: React.ComponentProps<typeof MenuPrimitive.MenuRadioGroup>) {
    return <MenuPrimitive.MenuRadioGroup {...props} />;
}

function DropdownMenuRadioItem({
    className,
    children,
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuRadioItem>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
}) {
    return (
        <MenuPrimitive.MenuRadioItem
            className={cn(
                "data-highlighted:bg-accent data-highlighted:text-accent-foreground relative flex cursor-default items-center gap-2 rounded-sm py-1.5 pr-2 pl-8 text-sm outline-hidden select-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
                className,
            )}
            {...props}
        >
            <span className="pointer-events-none absolute left-2 flex size-3.5 items-center justify-center">
                <MenuPrimitive.MenuItemIndicator>
                    <CircleIcon className="size-2 fill-current" />
                </MenuPrimitive.MenuItemIndicator>
            </span>
            {children}
        </MenuPrimitive.MenuRadioItem>
    );
}

function DropdownMenuLabel({
    className,
    inset,
    ...props
}: React.ComponentProps<'div'> & {
    inset?: boolean;
}) {
    return (
        <div
            data-slot="dropdown-menu-label"
            data-inset={inset}
            className={cn('px-2 py-1.5 text-sm font-medium data-[inset]:pl-8', className)}
            {...props}
        />
    );
}

function DropdownMenuSeparator({
    className,
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuSeparator>, 'className'> & {
    className?: string;
}) {
    return <MenuPrimitive.MenuSeparator className={cn('bg-border -mx-1 my-1 h-px', className)} {...props} />;
}

function DropdownMenuShortcut({ className, ...props }: React.ComponentProps<'span'>) {
    return (
        <span
            data-slot="dropdown-menu-shortcut"
            className={cn('text-muted-foreground ml-auto text-xs tracking-widest', className)}
            {...props}
        />
    );
}

const DropdownMenuSub = MenuPrimitive.MenuSub;

function DropdownMenuSubTrigger({
    className,
    inset,
    children,
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuSubTrigger>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
    inset?: boolean;
}) {
    return (
        <MenuPrimitive.MenuSubTrigger
            data-inset={inset}
            className={cn(
                'data-highlighted:bg-accent data-highlighted:text-accent-foreground data-open:bg-accent data-open:text-accent-foreground flex cursor-default items-center rounded-sm px-2 py-1.5 text-sm outline-hidden select-none data-[inset]:pl-8',
                className,
            )}
            {...props}
        >
            {children}
            <ChevronRightIcon className="ml-auto size-4" />
        </MenuPrimitive.MenuSubTrigger>
    );
}

function DropdownMenuSubContent({
    className,
    ...props
}: Omit<React.ComponentProps<typeof MenuPrimitive.MenuSubContent>, 'className'> & {
    className?: string;
}) {
    return (
        <MenuPrimitive.MenuSubContent
            className={cn(
                'bg-popover text-popover-foreground data-open:animate-in data-closed:animate-out data-closed:fill-mode-forwards data-closed:fade-out-0 data-open:fade-in-0 data-closed:zoom-out-95 data-open:zoom-in-95 data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2 z-50 min-w-[8rem] overflow-hidden rounded-md border p-1 shadow-lg',
                className,
            )}
            {...props}
        />
    );
}

export {
    DropdownMenu,
    DropdownMenuTrigger,
    DropdownMenuContent,
    DropdownMenuGroup,
    DropdownMenuLabel,
    DropdownMenuItem,
    DropdownMenuCheckboxItem,
    DropdownMenuRadioGroup,
    DropdownMenuRadioItem,
    DropdownMenuSeparator,
    DropdownMenuShortcut,
    DropdownMenuSub,
    DropdownMenuSubTrigger,
    DropdownMenuSubContent,
};
