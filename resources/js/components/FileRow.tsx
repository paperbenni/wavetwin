import type { LucideIcon } from 'lucide-react';
import { FileAudio } from 'lucide-react';
import type { ReactNode } from 'react';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';

export function FileStatusBadge({
    label,
    icon: Icon,
    variant = 'secondary',
    iconClassName,
}: {
    label: string;
    icon: LucideIcon;
    variant?: 'default' | 'secondary' | 'destructive' | 'outline' | 'ghost' | 'link';
    iconClassName?: string;
}) {
    return (
        <Badge variant={variant} className="shrink-0">
            <Icon aria-hidden="true" data-icon="inline-start" className={iconClassName} />
            {label}
        </Badge>
    );
}

interface FileRowProps {
    filename: string;
    meta?: string;
    metaMono?: boolean;
    secondaryMeta?: string;
    badge?: ReactNode;
    trailing?: ReactNode;
    className?: string;
}

export function FileRow({ filename, meta, metaMono = false, secondaryMeta, badge, trailing, className }: FileRowProps) {
    return (
        <div className={cn('flex min-w-0 items-start gap-3', className)}>
            <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-muted text-foreground">
                <FileAudio aria-hidden="true" className="size-5" />
            </div>
            <div className="min-w-0 flex-1">
                <div className="text-sm leading-snug font-medium break-words text-foreground">{filename}</div>
                {meta && (
                    <div
                        className={cn(
                            'mt-0.5 text-xs leading-relaxed break-words text-muted-foreground',
                            metaMono && 'font-mono',
                        )}
                    >
                        {meta}
                    </div>
                )}
                {secondaryMeta && (
                    <div className="mt-0.5 font-mono text-xs leading-relaxed break-words text-muted-foreground">
                        {secondaryMeta}
                    </div>
                )}
            </div>
            {badge && <div className="flex shrink-0 items-center self-start">{badge}</div>}
            {trailing && (
                <div className="shrink-0 self-start text-right text-xs text-muted-foreground tabular-nums">
                    {trailing}
                </div>
            )}
        </div>
    );
}
