import * as SheetPrimitive from '@ui-sdk/react/drawer';
import { XIcon } from 'lucide-react';
import * as React from 'react';

import { cn } from '@/lib/utils';

type SheetSide = 'top' | 'right' | 'bottom' | 'left';

const SheetSideContext = React.createContext<SheetSide>('right');

function Sheet({
    side = 'right',
    ...props
}: Omit<React.ComponentProps<typeof SheetPrimitive.Drawer>, 'side'> & {
    side?: SheetSide;
}) {
    return (
        <SheetSideContext.Provider value={side}>
            <SheetPrimitive.Drawer side={side} {...props} />
        </SheetSideContext.Provider>
    );
}

const SheetTrigger = SheetPrimitive.DrawerTrigger;

const SheetClose = SheetPrimitive.DrawerClose;

function SheetOverlay({
    className,
    ...props
}: Omit<React.ComponentProps<typeof SheetPrimitive.DrawerBackdrop>, 'className'> & {
    className?: string;
}) {
    return <SheetPrimitive.DrawerBackdrop className={cn('fixed inset-0 z-50 m-0 bg-black/80', className)} {...props} />;
}

function SheetContent({
    className,
    children,
    ...props
}: Omit<React.ComponentProps<typeof SheetPrimitive.DrawerContent>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
}) {
    const side = React.useContext(SheetSideContext);

    return (
        <>
            <SheetOverlay />
            <SheetPrimitive.DrawerContent
                className={cn(
                    'bg-background flex flex-col gap-4 shadow-lg outline-none',
                    side === 'right' && 'h-full w-3/4 border-l sm:max-w-sm',
                    side === 'left' && 'h-full w-3/4 border-r sm:max-w-sm',
                    side === 'top' && 'h-auto w-full border-b',
                    side === 'bottom' && 'h-auto w-full border-t',
                    className,
                )}
                {...props}
            >
                {children}
                <SheetPrimitive.DrawerClose className="ring-offset-background focus:ring-ring absolute top-4 right-4 rounded-xs opacity-70 transition-opacity hover:opacity-100 focus:ring-2 focus:ring-offset-2 focus:outline-hidden disabled:pointer-events-none">
                    <XIcon className="size-4" />
                    <span className="sr-only">Close</span>
                </SheetPrimitive.DrawerClose>
            </SheetPrimitive.DrawerContent>
        </>
    );
}

function SheetHeader({ className, ...props }: React.ComponentProps<'div'>) {
    return <div data-slot="sheet-header" className={cn('flex flex-col gap-1.5 p-4', className)} {...props} />;
}

function SheetFooter({ className, ...props }: React.ComponentProps<'div'>) {
    return <div data-slot="sheet-footer" className={cn('mt-auto flex flex-col gap-2 p-4', className)} {...props} />;
}

function SheetTitle({
    className,
    ...props
}: Omit<React.ComponentProps<typeof SheetPrimitive.DrawerTitle>, 'className'> & {
    className?: string;
}) {
    return <SheetPrimitive.DrawerTitle className={cn('text-foreground font-semibold', className)} {...props} />;
}

function SheetDescription({
    className,
    ...props
}: Omit<React.ComponentProps<typeof SheetPrimitive.DrawerDescription>, 'className'> & {
    className?: string;
}) {
    return <SheetPrimitive.DrawerDescription className={cn('text-muted-foreground text-sm', className)} {...props} />;
}

export { Sheet, SheetTrigger, SheetClose, SheetContent, SheetHeader, SheetFooter, SheetTitle, SheetDescription };
