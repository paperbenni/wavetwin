import { Link } from '@inertiajs/react';
import { ChevronRight } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { countLabel, formatBitrate, formatBytes, formatScore, joinParts, pluralize } from '@/lib/format';
import type { LibraryGroupRow } from '@/lib/types';
import { cn } from '@/lib/utils';

interface GroupRowProps {
    libraryId: string;
    group: LibraryGroupRow;
    interactive: boolean;
}

export function GroupRow({ libraryId, group, interactive }: GroupRowProps) {
    const copyCount = typeof group.copyCount === 'number' ? group.copyCount : 0;
    const copyLabel = countLabel(copyCount, 'copy', 'copies');
    const reclaimLabel = `Reclaim ${formatBytes(group.reclaimableBytes ?? 0)}`;
    const subtitle = group.subtitle?.trim();
    const keeperMeta = joinParts([
        group.keeperFormat,
        typeof group.keeperBitrateKbps === 'number' && group.keeperBitrateKbps > 0
            ? formatBitrate(group.keeperBitrateKbps)
            : null,
        typeof group.keeperScore === 'number' ? `score ${formatScore(group.keeperScore)}` : null,
    ]);
    const keeperLine = `Keep ${group.keeperFilename ?? 'the selected copy'}${keeperMeta ? ` · ${keeperMeta}` : ''}`;
    const ariaLabel = `Compare ${copyCount} ${pluralize(copyCount, 'copy', 'copies')} of ${group.title}`;

    const body = (
        <div className="flex items-stretch gap-3">
            <div className="min-w-0 flex-1">
                <h3 className="break-words text-[16px] font-semibold leading-snug line-clamp-2">{group.title}</h3>
                {subtitle && (
                    <p className="mt-0.5 break-words text-[13px] leading-[1.45] text-muted-foreground">{subtitle}</p>
                )}
                <p className="mt-1 truncate text-[13px] leading-[1.45] text-muted-foreground" title={keeperLine}>
                    {keeperLine}
                </p>
                <div className="mt-2 flex items-center justify-between gap-2 sm:hidden">
                    <span className="text-[13px] text-muted-foreground tnum">
                        {copyLabel} · {reclaimLabel}
                    </span>
                    <ChevronRight aria-hidden="true" className="size-5 shrink-0 text-muted-foreground" />
                </div>
            </div>
            <div className="hidden shrink-0 flex-col items-end justify-between gap-2 sm:flex">
                <Badge
                    variant="secondary"
                    className="rounded-md border-transparent bg-secondary px-2 py-0.5 text-[12px] font-medium text-secondary-foreground"
                >
                    {copyLabel}
                </Badge>
                <span className="flex items-center gap-1 text-[14px] font-medium tnum">
                    {reclaimLabel}
                    <ChevronRight
                        aria-hidden="true"
                        className="size-5 shrink-0 text-muted-foreground transition-fast group-hover:text-foreground"
                    />
                </span>
            </div>
        </div>
    );

    const baseClass = 'block w-full rounded-xl border border-border bg-card p-4 text-left sm:p-5';

    if (!interactive) {
        return (
            <div aria-disabled="true" className={cn(baseClass, 'cursor-not-allowed opacity-60')}>
                {body}
            </div>
        );
    }

    return (
        <Link
            href={`/libraries/${libraryId}/groups/${group.id}`}
            aria-label={ariaLabel}
            className={cn(baseClass, 'group transition-fast hover:bg-accent/40 focus-visible:bg-accent/40')}
        >
            {body}
        </Link>
    );
}
