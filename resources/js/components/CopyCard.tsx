import { Check, ChevronRight } from 'lucide-react';
import type { ReactNode } from 'react';
import { AudioPlayer } from '@/components/AudioPlayer';
import { Badge } from '@/components/ui/badge';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Separator } from '@/components/ui/separator';
import {
    formatBitrate,
    formatBytes,
    formatDuration,
    formatPoints,
    formatSampleRate,
    formatScore,
    joinParts,
} from '@/lib/format';
import { copyPath, groupTagline } from '@/lib/group';
import type { GroupCopy, GroupDetail } from '@/lib/types';
import { cn } from '@/lib/utils';

function visibleTags(copy: GroupCopy, group: GroupDetail): string {
    const skip = new Set<string>();
    for (const raw of [group.title, group.subtitle, group.artist, group.album, groupTagline(group)]) {
        if (!raw) {
            continue;
        }
        skip.add(raw.trim().toLowerCase());
        for (const part of raw.split('·')) {
            const trimmed = part.trim().toLowerCase();
            if (trimmed) {
                skip.add(trimmed);
            }
        }
    }

    const tags: string[] = [];
    const seen = new Set<string>();
    for (const raw of [copy.title, copy.artist, copy.album]) {
        const value = (raw ?? '').trim();
        if (!value) {
            continue;
        }
        const key = value.toLowerCase();
        if (skip.has(key) || seen.has(key)) {
            continue;
        }
        seen.add(key);
        tags.push(value);
    }

    return tags.join(' · ');
}

function DetailRow({
    label,
    children,
    mono = false,
    stacked = false,
}: {
    label: string;
    children: ReactNode;
    mono?: boolean;
    stacked?: boolean;
}) {
    if (stacked) {
        return (
            <div>
                <dt className="text-muted-foreground">{label}</dt>
                <dd className={cn('mt-0.5 min-w-0 text-left wrap-anywhere', mono && 'font-mono text-[12px] break-all')}>
                    {children}
                </dd>
            </div>
        );
    }

    return (
        <div className="grid grid-cols-[minmax(4.25rem,auto)_1fr] gap-x-3 gap-y-0.5">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className={cn('min-w-0 text-right', mono && 'font-mono text-[12px] break-all')}>{children}</dd>
        </div>
    );
}

export function CopyCard({ copy, group, isKeeper }: { copy: GroupCopy; group: GroupDetail; isKeeper: boolean }) {
    const score = copy.score ?? { total: 0, components: [] };
    const tagLine = visibleTags(copy, group);
    const relativeDir = copy.relativeDir?.trim() ?? '';
    const folderLabel = relativeDir || 'In library root';
    const format = copy.format || 'Audio';
    const scoreText = formatScore(score.total);
    const showCodec =
        Boolean(copy.codec) &&
        copy.codec.trim().length > 0 &&
        copy.codec.trim().toLowerCase() !== format.trim().toLowerCase();
    const fullPath = copyPath(copy);
    const metaLine = joinParts([
        formatBitrate(copy.bitrateKbps),
        formatSampleRate(copy.sampleRateHz),
        formatBytes(copy.sizeBytes),
        formatDuration(copy.durationSec),
    ]);
    const headingId = `copy-${copy.trackId}-title`;

    return (
        <article
            aria-labelledby={headingId}
            className="copy-card flex flex-col gap-3 rounded-xl border border-border bg-card p-4 sm:p-5"
        >
            <div className="flex items-start justify-between gap-3">
                <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <h3 id={headingId} className="min-w-0 break-words text-[15px] font-semibold leading-snug">
                            {copy.filename}
                        </h3>
                        {(isKeeper || copy.recommended) && (
                            <span className="flex flex-wrap items-center gap-1.5">
                                {isKeeper && (
                                    <Badge className="rounded-md border-transparent bg-accent px-2 py-0.5 text-[11px] font-medium text-accent-foreground">
                                        Keeping
                                    </Badge>
                                )}
                                {copy.recommended && (
                                    <Badge className="gap-1 rounded-md border-transparent bg-accent px-2 py-0.5 text-[11px] font-medium text-accent-foreground">
                                        <Check aria-hidden="true" className="size-3" />
                                        Recommended
                                    </Badge>
                                )}
                            </span>
                        )}
                    </div>
                    <p
                        className="mt-0.5 truncate font-mono text-[12px] text-muted-foreground"
                        title={relativeDir || fullPath || copy.filename}
                    >
                        {folderLabel}
                    </p>
                </div>
                <div role="group" aria-label={`Quality score ${scoreText}`} className="shrink-0 text-right">
                    <span aria-hidden="true" className="text-[12px] text-muted-foreground">
                        Score{' '}
                    </span>
                    <span aria-hidden="true" className="text-[15px] font-semibold tnum">
                        {scoreText}
                    </span>
                </div>
            </div>

            <AudioPlayer
                id={copy.trackId}
                src={copy.audioUrl}
                filename={copy.filename}
                format={format}
                mime={copy.mime}
                durationSec={copy.durationSec}
            />

            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                <Badge
                    variant="secondary"
                    className="rounded-md border-transparent bg-muted px-2 py-0.5 text-[12px] font-medium text-foreground"
                >
                    {format}
                </Badge>
                <span className="text-[13px] text-muted-foreground tnum">{metaLine}</span>
            </div>

            {tagLine && <p className="break-words text-[13px] leading-[1.45] text-muted-foreground">{tagLine}</p>}

            <Collapsible defaultOpen={Boolean(copy.recommended)} className="border-t border-border pt-1">
                <CollapsibleTrigger className="flex min-h-11 w-full items-center gap-1.5 rounded-lg text-left text-[13px] font-medium text-muted-foreground transition-fast hover:text-foreground">
                    <ChevronRight aria-hidden="true" className="disclosure-chevron size-4 shrink-0" />
                    Details and score
                </CollapsibleTrigger>
                <CollapsibleContent className="pt-2">
                    <div className="copy-details-grid">
                        <section aria-label="File details">
                            <h4 className="mb-2 text-[12px] font-medium text-muted-foreground">File</h4>
                            <dl className="space-y-1.5 text-[13px]">
                                <DetailRow label="Format">{format}</DetailRow>
                                {showCodec && (
                                    <DetailRow label="Codec" mono>
                                        {copy.codec}
                                    </DetailRow>
                                )}
                                <DetailRow label="Bitrate">{formatBitrate(copy.bitrateKbps)}</DetailRow>
                                <DetailRow label="Sample rate">{formatSampleRate(copy.sampleRateHz)}</DetailRow>
                                <DetailRow label="Size">{formatBytes(copy.sizeBytes)}</DetailRow>
                                <DetailRow label="Duration">{formatDuration(copy.durationSec)}</DetailRow>
                                <DetailRow label="Path" mono stacked>
                                    <span>{fullPath}</span>
                                </DetailRow>
                            </dl>
                        </section>
                        <section aria-label="Quality score">
                            <h4 className="mb-2 text-[12px] font-medium text-muted-foreground">Quality score</h4>
                            <dl className="space-y-1.5 text-[13px]">
                                {(score.components ?? []).map((component, index) => (
                                    <div
                                        key={`${component.label}-${index}`}
                                        className="flex items-baseline justify-between gap-3"
                                    >
                                        <dt className="min-w-0 text-muted-foreground">{component.label}</dt>
                                        <dd className="shrink-0 tnum">{formatPoints(component.points)}</dd>
                                    </div>
                                ))}
                                {(score.components ?? []).length > 0 && <Separator className="my-1" />}
                                <div className="flex items-baseline justify-between gap-3 font-medium">
                                    <dt>Total</dt>
                                    <dd className="tnum">{scoreText}</dd>
                                </div>
                            </dl>
                        </section>
                    </div>
                </CollapsibleContent>
            </Collapsible>
        </article>
    );
}
