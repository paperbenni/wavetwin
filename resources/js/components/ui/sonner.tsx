import { Toast, ToastAction, ToastClose, ToastDescription, ToastRegion, ToastTitle } from '@ui-sdk/react/toast';
import { CircleAlertIcon, CircleCheckIcon, InfoIcon, LoaderCircleIcon, TriangleAlertIcon } from 'lucide-react';
import type * as React from 'react';
import { useFlashToast } from '@/hooks/use-flash-toast';
import { cn } from '@/lib/utils';

const icons = {
    success: CircleCheckIcon,
    info: InfoIcon,
    warning: TriangleAlertIcon,
    error: CircleAlertIcon,
    loading: LoaderCircleIcon,
} as const;

function Toaster({
    className,
    ...props
}: Omit<React.ComponentProps<typeof ToastRegion>, 'className' | 'children'> & {
    className?: string;
}) {
    useFlashToast();

    return (
        <ToastRegion
            side="bottom"
            align="end"
            className={cn(
                'toaster group right-6 bottom-6 h-(--toast-front-height) w-[356px] data-expanded:h-[calc(var(--toast-stack-height)+(var(--toast-count)-1)*14px)] max-sm:right-4 max-sm:bottom-4 max-sm:left-4 max-sm:w-auto',
                className,
            )}
            {...props}
        >
            {(item) => {
                const Icon = item.type === 'default' ? null : icons[item.type];

                return (
                    <Toast className="absolute inset-x-0 bottom-0 z-[calc(100-var(--toast-index))] flex h-(--toast-height) items-center gap-1.5 overflow-hidden rounded-lg border bg-popover p-4 text-[13px] text-popover-foreground shadow-[0_4px_12px_rgba(0,0,0,0.1)] transition-[translate,scale,opacity,height] duration-400 select-none [--y:calc(var(--toast-index)*-14px)] [scale:calc(1-var(--toast-index)*0.05)] [translate:var(--toast-swipe-x,0px)_calc(var(--y)+var(--toast-swipe-y,0px))] not-data-front:not-data-expanded:h-(--toast-front-height) data-expanded:[--y:calc(-1*(var(--toast-offset)+var(--toast-index)*14px))] data-expanded:[scale:1] data-ending-style:opacity-0 data-starting-style:transition-none data-starting-style:not-data-front:opacity-0 data-starting-style:data-front:[--y:100%] data-swiping:transition-none motion-reduce:transition-opacity">
                        {Icon && (
                            <Icon
                                aria-hidden="true"
                                className={cn(
                                    '-ml-0.5 mr-1 size-4 shrink-0',
                                    item.type === 'loading'
                                        ? 'animate-spin'
                                        : 'fill-current [&>:not(:first-child)]:stroke-popover',
                                )}
                            />
                        )}
                        <div className="flex min-w-0 flex-col gap-0.5">
                            <ToastTitle className="leading-normal font-medium" />
                            <ToastDescription className="leading-snug text-muted-foreground" />
                        </div>
                        {item.cancel && (
                            <ToastClose
                                action={item.cancel.onCancel}
                                className="ml-auto h-6 shrink-0 rounded-sm bg-muted px-2 text-xs font-medium"
                            >
                                {item.cancel.label}
                            </ToastClose>
                        )}
                        <ToastAction
                            className={cn(
                                'h-6 shrink-0 rounded-sm bg-primary px-2 text-xs font-medium text-primary-foreground',
                                !item.cancel && 'ml-auto',
                            )}
                        />
                    </Toast>
                );
            }}
        </ToastRegion>
    );
}

export { Toaster };
