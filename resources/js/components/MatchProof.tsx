import { ChevronRight, Loader2 } from 'lucide-react';
import { Panel } from '@/components/Panels';
import { Button } from '@/components/ui/button';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { formatRatio, formatSeconds } from '@/lib/format';
import { bridgeCopyIndex, findPair } from '@/lib/group';
import type { GroupCopy, NormalizedPair } from '@/lib/types';
import { cn } from '@/lib/utils';

interface MatchProofProps {
    copies: GroupCopy[];
    pairs: NormalizedPair[];
    busy: boolean;
    onMarkFalsePositive: () => void;
}

export function MatchProof({ copies, pairs, busy, onMarkFalsePositive }: MatchProofProps) {
    const maxDiff = pairs.reduce((max, pair) => Math.max(max, pair.durationDiffSec), 0);
    const summary = `Fingerprints more than 80% similar, durations within ${formatSeconds(maxDiff)}`;

    const description = (first: number, second: number): { text: string; status: string; direct: boolean } => {
        const pair = findPair(pairs, copies[first].trackId, copies[second].trackId);
        if (!pair) {
            return { text: 'Not compared', status: 'Not compared', direct: false };
        }

        if (pair.direct) {
            return {
                text: `${formatRatio(pair.ratio)} · ${formatSeconds(pair.durationDiffSec)}`,
                status: 'Direct match',
                direct: true,
            };
        }

        const bridge = bridgeCopyIndex(copies, pairs, first, second);
        return {
            text: `${formatRatio(pair.ratio)} · ${formatSeconds(pair.durationDiffSec)}`,
            status: bridge !== null ? `Linked through copy ${bridge + 1}` : 'Not directly matched',
            direct: false,
        };
    };

    return (
        <Panel padded={false} className="overflow-hidden">
            <Collapsible>
                <CollapsibleTrigger className="flex min-h-11 w-full items-start gap-2 px-4 py-3 text-left sm:px-5">
                    <ChevronRight
                        aria-hidden="true"
                        className="disclosure-chevron mt-0.5 size-4 shrink-0 text-muted-foreground"
                    />
                    <span className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                        <span className="text-[14px] font-medium">How these were matched</span>
                        <span className="text-[13px] text-muted-foreground">{summary}</span>
                    </span>
                </CollapsibleTrigger>
                <CollapsibleContent className="border-t border-border px-4 pb-4 pt-4 sm:px-5">
                    <p className="text-[13px] leading-relaxed text-muted-foreground">
                        Each file gets an acoustic fingerprint. Two files are grouped when their fingerprints are more
                        than 80% similar and their durations differ by 3.0 seconds or less. Files can also join a group
                        through another copy.
                    </p>

                    <p className="mt-3 text-[13px] text-muted-foreground">
                        {copies.map((copy, index) => (
                            <span key={copy.trackId}>
                                {index > 0 ? ', ' : ''}
                                <span className="tnum">#{index + 1}</span> = {copy.filename}
                            </span>
                        ))}
                    </p>

                    <div className="mt-3 hidden overflow-x-auto rounded-lg border border-border sm:block">
                        <table className="w-full border-collapse text-[13px] [&_tr:last-child>*]:border-b-0">
                            <thead>
                                <tr>
                                    <th scope="col" className="w-12 bg-muted/40 px-3 py-2 text-left font-medium">
                                        <span className="sr-only">Copy</span>
                                    </th>
                                    {copies.map((copy, index) => (
                                        <th
                                            key={copy.trackId}
                                            scope="col"
                                            className="border-l border-border bg-muted/40 px-3 py-2 text-left font-medium tnum"
                                        >
                                            #{index + 1}
                                        </th>
                                    ))}
                                </tr>
                            </thead>
                            <tbody>
                                {copies.map((rowCopy, rowIndex) => (
                                    <tr key={rowCopy.trackId}>
                                        <th
                                            scope="row"
                                            className="border-b border-border px-3 py-2 text-left font-medium tnum"
                                        >
                                            #{rowIndex + 1}
                                        </th>
                                        {copies.map((colCopy, colIndex) => {
                                            if (rowIndex === colIndex) {
                                                return (
                                                    <td
                                                        key={colCopy.trackId}
                                                        className="border-b border-l border-border px-3 py-2 align-top text-muted-foreground"
                                                    >
                                                        <span aria-label="Same copy">·</span>
                                                    </td>
                                                );
                                            }

                                            const cell = description(
                                                Math.min(rowIndex, colIndex),
                                                Math.max(rowIndex, colIndex),
                                            );
                                            const pair = findPair(
                                                pairs,
                                                copies[Math.min(rowIndex, colIndex)].trackId,
                                                copies[Math.max(rowIndex, colIndex)].trackId,
                                            );

                                            return (
                                                <td
                                                    key={colCopy.trackId}
                                                    className="border-b border-l border-border px-3 py-2 align-top"
                                                >
                                                    {pair ? (
                                                        <>
                                                            <div className="whitespace-nowrap tnum">{cell.text}</div>
                                                            <div
                                                                className={cn(
                                                                    'mt-0.5 text-[12px]',
                                                                    cell.direct ? 'text-ok' : 'text-muted-foreground',
                                                                )}
                                                            >
                                                                {cell.status}
                                                            </div>
                                                        </>
                                                    ) : (
                                                        <span className="text-muted-foreground">Not compared</span>
                                                    )}
                                                </td>
                                            );
                                        })}
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                    </div>

                    <ul className="mt-3 space-y-1.5 text-[13px] sm:hidden">
                        {copies.flatMap((rowCopy, rowIndex) =>
                            copies.slice(rowIndex + 1).map((colCopy, offset) => {
                                const colIndex = rowIndex + 1 + offset;
                                const cell = description(rowIndex, colIndex);
                                const pair = findPair(pairs, rowCopy.trackId, colCopy.trackId);
                                return (
                                    <li key={`${rowCopy.trackId}-${colCopy.trackId}`} className="leading-[1.45]">
                                        <span className="tnum">#{rowIndex + 1}</span> and{' '}
                                        <span className="tnum">#{colIndex + 1}</span>:{' '}
                                        {pair ? (
                                            <>
                                                {formatRatio(pair.ratio)} similar, {formatSeconds(pair.durationDiffSec)}{' '}
                                                apart,{' '}
                                                <span className={cell.direct ? 'text-ok' : 'text-muted-foreground'}>
                                                    {cell.direct
                                                        ? 'direct match'
                                                        : cell.status === 'Not directly matched'
                                                          ? 'not a direct match'
                                                          : cell.status.toLowerCase()}
                                                </span>
                                                .
                                            </>
                                        ) : (
                                            <span className="text-muted-foreground">not compared.</span>
                                        )}
                                    </li>
                                );
                            }),
                        )}
                    </ul>

                    <div className="mt-4 border-t border-border pt-3">
                        <p className="text-[13px] leading-[1.45] text-muted-foreground">
                            Not actually duplicates? Marking as a false positive keeps every file untouched and skips
                            this group from now on.
                        </p>
                        <Button
                            type="button"
                            variant="ghost"
                            disabled={busy}
                            onClick={onMarkFalsePositive}
                            className="mt-2 w-full md:hidden"
                        >
                            {busy ? <Loader2 aria-hidden="true" className="size-4 animate-spin" /> : null}
                            {busy ? 'Marking...' : 'Mark as false positive'}
                        </Button>
                    </div>
                </CollapsibleContent>
            </Collapsible>
        </Panel>
    );
}
