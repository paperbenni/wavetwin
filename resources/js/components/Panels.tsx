import type { ComponentProps, ReactNode } from 'react';
import { Alert } from '@/components/ui/alert';
import { Card } from '@/components/ui/card';
import { cn } from '@/lib/utils';

interface PanelProps extends ComponentProps<'div'> {
    padded?: boolean;
}

export function Panel({ className, padded = true, children, ...props }: PanelProps) {
    return (
        <Card
            className={cn('gap-4 rounded-xl border-border bg-card py-0 shadow-none', padded && 'p-4 sm:p-5', className)}
            {...props}
        >
            {children}
        </Card>
    );
}

interface MessagePanelProps {
    title: string;
    body?: ReactNode;
    actions?: ReactNode;
    as?: 'h1' | 'h2';
    icon?: ReactNode;
    className?: string;
    titleClassName?: string;
    id?: string;
}

export function MessagePanel({
    title,
    body,
    actions,
    as = 'h1',
    icon,
    className,
    titleClassName,
    id,
}: MessagePanelProps) {
    const Heading = as;

    return (
        <Panel padded={false} className={cn('items-center px-5 py-10 text-center sm:px-8', className)}>
            {icon}
            <Heading
                id={id}
                tabIndex={as === 'h1' ? -1 : undefined}
                className={cn(as === 'h1' ? 'page-title focus-target' : 'text-[17px] font-semibold', titleClassName)}
            >
                {title}
            </Heading>
            {body && (
                <div className="max-w-lg text-[14px] leading-relaxed text-muted-foreground">
                    {typeof body === 'string' ? <p>{body}</p> : body}
                </div>
            )}
            {actions && (
                <div className="mt-2 flex flex-col items-center gap-2 sm:flex-row sm:justify-center">{actions}</div>
            )}
        </Panel>
    );
}

interface ErrorAlertProps extends Omit<ComponentProps<'div'>, 'title'> {
    title?: string;
    children: ReactNode;
}

export function ErrorAlert({ title, children, className, ...props }: ErrorAlertProps) {
    return (
        <Alert variant="destructive" className={cn('rounded-xl', className)} {...props}>
            <svg
                aria-hidden="true"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="1.75"
                strokeLinecap="round"
                strokeLinejoin="round"
                className="mt-0.5 size-4 shrink-0"
            >
                <circle cx="12" cy="12" r="10" />
                <line x1="12" x2="12" y1="8" y2="12" />
                <line x1="12" x2="12.01" y1="16" y2="16" />
            </svg>
            <div className="col-start-2 min-w-0 space-y-1">
                {title && <p className="text-sm font-medium text-foreground">{title}</p>}
                <div className="text-[13px] leading-[1.45] text-destructive [overflow-wrap:anywhere]">{children}</div>
            </div>
        </Alert>
    );
}
