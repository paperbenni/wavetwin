import * as DialogPrimitive from '@ui-sdk/react/dialog';
import { XIcon } from 'lucide-react';
import * as React from 'react';

import { cn } from '@/lib/utils';

const Dialog = DialogPrimitive.Dialog;

const DialogTrigger = DialogPrimitive.DialogTrigger;

const DialogClose = DialogPrimitive.DialogClose;

function DialogOverlay({
    className,
    ...props
}: Omit<React.ComponentProps<typeof DialogPrimitive.DialogBackdrop>, 'className'> & {
    className?: string;
}) {
    return (
        <DialogPrimitive.DialogBackdrop
            className={cn(
                'data-open:animate-in data-closed:animate-out data-closed:fill-mode-forwards data-closed:fade-out-0 data-open:fade-in-0 fixed inset-0 z-50 m-0 bg-black/40 duration-200',
                className,
            )}
            {...props}
        />
    );
}

function DialogContent({
    className,
    children,
    ...props
}: Omit<React.ComponentProps<typeof DialogPrimitive.DialogContent>, 'className' | 'children'> & {
    className?: string;
    children?: React.ReactNode;
}) {
    return (
        <>
            <DialogOverlay />
            <DialogPrimitive.DialogContent
                className={cn(
                    'bg-background data-open:animate-in data-closed:animate-out data-closed:fill-mode-forwards data-closed:fade-out-0 data-open:fade-in-0 data-closed:zoom-out-95 data-open:zoom-in-95 fixed top-[50%] left-[50%] z-50 grid w-[calc(100%-2rem)] max-w-[calc(100%-2rem)] translate-x-[-50%] translate-y-[-50%] gap-4 rounded-2xl border p-5 shadow-lg duration-200 sm:max-w-lg sm:p-6',
                    className,
                )}
                {...props}
            >
                {children}
                <DialogPrimitive.DialogClose
                    aria-label="Close dialog"
                    className="ring-offset-background focus:ring-ring absolute top-2 right-2 inline-flex size-11 items-center justify-center rounded-lg opacity-70 transition-fast hover:bg-accent hover:opacity-100 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 disabled:pointer-events-none"
                >
                    <XIcon className="size-5" />
                    <span className="sr-only">Close</span>
                </DialogPrimitive.DialogClose>
            </DialogPrimitive.DialogContent>
        </>
    );
}

function DialogHeader({ className, ...props }: React.ComponentProps<'div'>) {
    return <div data-slot="dialog-header" className={cn('flex flex-col gap-2 text-left', className)} {...props} />;
}

function DialogFooter({ className, ...props }: React.ComponentProps<'div'>) {
    return (
        <div
            data-slot="dialog-footer"
            className={cn('flex flex-col-reverse gap-2 sm:flex-row sm:justify-end', className)}
            {...props}
        />
    );
}

function DialogTitle({
    className,
    ...props
}: Omit<React.ComponentProps<typeof DialogPrimitive.DialogTitle>, 'className'> & {
    className?: string;
}) {
    return (
        <DialogPrimitive.DialogTitle className={cn('text-[18px] leading-tight font-semibold', className)} {...props} />
    );
}

function DialogDescription({
    className,
    ...props
}: Omit<React.ComponentProps<typeof DialogPrimitive.DialogDescription>, 'className'> & {
    className?: string;
}) {
    return <DialogPrimitive.DialogDescription className={cn('text-muted-foreground text-sm', className)} {...props} />;
}

export {
    Dialog,
    DialogClose,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogOverlay,
    DialogTitle,
    DialogTrigger,
};
