import * as NavigationMenuPrimitive from '@ui-sdk/react/navigation-menu';
import { cva } from 'class-variance-authority';
import { ChevronDownIcon } from 'lucide-react';
import * as React from 'react';

import { cn } from '@/lib/utils';

function NavigationMenu({
    className,
    children,
    viewport = true,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenu>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
    viewport?: boolean;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenu
            data-viewport={viewport}
            className={cn(
                'group/navigation-menu relative flex max-w-max flex-1 items-center justify-center',
                className,
            )}
            {...props}
        >
            {children}
            {viewport && <NavigationMenuViewport />}
        </NavigationMenuPrimitive.NavigationMenu>
    );
}

function NavigationMenuList({
    className,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuList>, 'className'> & {
    className?: string;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenuList
            className={cn('group flex flex-1 list-none items-center justify-center gap-1', className)}
            {...props}
        />
    );
}

function NavigationMenuItem({
    className,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuItem>, 'className'> & {
    className?: string;
}) {
    return <NavigationMenuPrimitive.NavigationMenuItem className={cn('relative', className)} {...props} />;
}

const navigationMenuTriggerStyle = cva(
    'group inline-flex h-9 w-max items-center justify-center rounded-md bg-background px-4 py-2 text-sm font-medium hover:bg-accent hover:text-accent-foreground focus:bg-accent focus:text-accent-foreground disabled:pointer-events-none disabled:opacity-50 data-current:bg-accent/50 data-open:bg-accent/50 data-current:text-accent-foreground ring-ring/10 dark:ring-ring/20 dark:outline-ring/40 outline-ring/50 transition-[color,box-shadow] focus-visible:ring-4 focus-visible:outline-1',
);

function NavigationMenuTrigger({
    className,
    children,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuTrigger>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenuTrigger
            className={cn(navigationMenuTriggerStyle(), 'group', className)}
            {...props}
        >
            {children}{' '}
            <ChevronDownIcon
                className="relative top-[1px] ml-1 size-3 transition duration-300 group-data-open:rotate-180"
                aria-hidden="true"
            />
        </NavigationMenuPrimitive.NavigationMenuTrigger>
    );
}

function NavigationMenuContent({
    className,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuContent>, 'className'> & {
    className?: string;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenuContent
            className={cn(
                'data-[motion^=from-]:animate-in data-[motion^=to-]:animate-out data-[motion^=to-]:fill-mode-forwards data-[motion^=from-]:fade-in data-[motion^=to-]:fade-out data-[motion=from-end]:slide-in-from-right-52 data-[motion=from-start]:slide-in-from-left-52 data-[motion=to-end]:slide-out-to-right-52 data-[motion=to-start]:slide-out-to-left-52 top-0 left-0 w-full p-2 pr-2.5 md:absolute md:w-auto',
                'group-data-[viewport=false]/navigation-menu:bg-popover group-data-[viewport=false]/navigation-menu:text-popover-foreground group-data-[viewport=false]/navigation-menu:data-open:animate-in group-data-[viewport=false]/navigation-menu:data-closed:animate-out group-data-[viewport=false]/navigation-menu:data-closed:fill-mode-forwards group-data-[viewport=false]/navigation-menu:data-closed:zoom-out-95 group-data-[viewport=false]/navigation-menu:data-open:zoom-in-95 group-data-[viewport=false]/navigation-menu:data-open:fade-in-0 group-data-[viewport=false]/navigation-menu:data-closed:fade-out-0 group-data-[viewport=false]/navigation-menu:top-full group-data-[viewport=false]/navigation-menu:mt-1.5 group-data-[viewport=false]/navigation-menu:overflow-hidden group-data-[viewport=false]/navigation-menu:rounded-md group-data-[viewport=false]/navigation-menu:border group-data-[viewport=false]/navigation-menu:shadow group-data-[viewport=false]/navigation-menu:duration-200 **:data-[slot=navigation-menu-link]:focus:ring-0 **:data-[slot=navigation-menu-link]:focus:outline-none',
                className,
            )}
            {...props}
        />
    );
}

function NavigationMenuViewport({
    className,
    sideOffset = 0,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuViewport>, 'className'> & {
    className?: string;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenuViewport
            sideOffset={sideOffset}
            className={cn(
                'origin-top-center bg-popover text-popover-foreground data-open:animate-in data-closed:animate-out data-closed:fill-mode-forwards data-closed:zoom-out-95 data-open:zoom-in-90 isolate z-50 mt-1.5 h-(--viewport-height) w-full overflow-hidden rounded-md border shadow md:w-(--viewport-width)',
                className,
            )}
            {...props}
        />
    );
}

function NavigationMenuLink({
    className,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuLink>, 'className'> & {
    className?: string;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenuLink
            className={cn(
                "hover:bg-accent hover:text-accent-foreground focus:bg-accent focus:text-accent-foreground data-current:bg-accent/50 data-current:text-accent-foreground ring-ring/10 dark:ring-ring/20 dark:outline-ring/40 outline-ring/50 [&_svg:not([class*='text-'])]:text-muted-foreground flex flex-col gap-1 rounded-sm p-2 text-sm transition-[color,box-shadow] focus-visible:ring-4 focus-visible:outline-1 [&_svg:not([class*='size-'])]:size-4",
                className,
            )}
            {...props}
        />
    );
}

function NavigationMenuIndicator({
    className,
    ...props
}: Omit<React.ComponentProps<typeof NavigationMenuPrimitive.NavigationMenuIndicator>, 'className' | 'children'> & {
    className?: string;
}) {
    return (
        <NavigationMenuPrimitive.NavigationMenuIndicator
            className={cn(
                'data-visible:animate-in not-data-visible:animate-out not-data-visible:fill-mode-forwards not-data-visible:fade-out data-visible:fade-in absolute top-full left-(--active-item-left) z-[1] flex h-1.5 w-(--active-item-width) items-end justify-center overflow-hidden',
                className,
            )}
            {...props}
        >
            <div className="bg-border relative top-[60%] h-2 w-2 rotate-45 rounded-tl-sm shadow-md" />
        </NavigationMenuPrimitive.NavigationMenuIndicator>
    );
}

export {
    NavigationMenu,
    NavigationMenuList,
    NavigationMenuItem,
    NavigationMenuContent,
    NavigationMenuTrigger,
    NavigationMenuLink,
    NavigationMenuIndicator,
    NavigationMenuViewport,
    navigationMenuTriggerStyle,
};
