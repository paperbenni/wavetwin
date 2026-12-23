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
    return <SheetPrimitive.DrawerBackdrop className={cn('fixed inset-0 z-50 m-0 bg-black/40', className)} {...props} />;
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
                    side === 'right' && 'h-dvh w-[86vw] max-w-sm rounded-l-2xl border-l',
                    side === 'left' && 'h-dvh w-[86vw] max-w-sm rounded-r-2xl border-r',
                    side === 'top' && 'h-auto w-full rounded-b-2xl border-b',
                    side === 'bottom' && 'h-auto w-full rounded-t-2xl border-t',
                    className,
                )}
                {...props}
            >
                {children}
                <SheetPrimitive.DrawerClose
                    aria-label="Close menu"
                    className="ring-offset-background focus:ring-ring absolute top-2 right-2 inline-flex size-11 items-center justify-center rounded-lg opacity-70 transition-fast hover:bg-accent hover:opacity-100 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 disabled:pointer-events-none"
                >
                    <XIcon className="size-5" />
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
