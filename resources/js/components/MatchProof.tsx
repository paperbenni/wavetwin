import { ChevronRight } from 'lucide-react';
import { Card } from '@/components/ui/card';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Separator } from '@/components/ui/separator';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { formatRatio, formatSeconds } from '@/lib/format';
import { bridgeCopyIndex, findPair } from '@/lib/group';
import type { GroupCopy, NormalizedPair } from '@/lib/types';
import { cn } from '@/lib/utils';

interface MatchProofProps {
    copies: GroupCopy[];
    pairs: NormalizedPair[];
}

export function MatchProof({ copies, pairs }: MatchProofProps) {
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
        <Card>
            <Collapsible>
                <CollapsibleTrigger className="group flex min-h-11 w-full items-start gap-2 px-6 py-4 text-left">
                    <ChevronRight
                        aria-hidden="true"
                        className="mt-0.5 size-4 shrink-0 text-muted-foreground transition-transform group-aria-expanded:rotate-90"
                    />
                    <span className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                        <span className="text-sm font-medium">How these were matched</span>
                        <span className="text-sm text-muted-foreground">{summary}</span>
                    </span>
                </CollapsibleTrigger>
                <CollapsibleContent className="border-t px-6 py-4">
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        Each file gets an acoustic fingerprint. Two files are grouped when their fingerprints are more
                        than 80% similar and their durations differ by 3.0 seconds or less. Files can also join a group
                        through another copy.
                    </p>

                    <p className="mt-3 text-sm text-muted-foreground">
                        {copies.map((copy, index) => (
                            <span key={copy.trackId}>
                                {index > 0 ? ', ' : ''}
                                <span className="tabular-nums">#{index + 1}</span> = {copy.filename}
                            </span>
                        ))}
                    </p>

                    <div className="mt-3">
                        <Table className="min-w-[32rem]">
                            <TableHeader>
                                <TableRow>
                                    <TableHead scope="col" className="w-12">
                                        <span className="sr-only">Copy</span>
                                    </TableHead>
                                    {copies.map((copy, index) => (
                                        <TableHead key={copy.trackId} scope="col" className="tabular-nums">
                                            #{index + 1}
                                        </TableHead>
                                    ))}
                                </TableRow>
                            </TableHeader>
                            <TableBody>
                                {copies.map((rowCopy, rowIndex) => (
                                    <TableRow key={rowCopy.trackId}>
                                        <TableHead scope="row" className="tabular-nums">
                                            #{rowIndex + 1}
                                        </TableHead>
                                        {copies.map((colCopy, colIndex) => {
                                            if (rowIndex === colIndex) {
                                                return (
                                                    <TableCell
                                                        key={colCopy.trackId}
                                                        className="align-top text-muted-foreground"
                                                    >
                                                        <span aria-label="Same copy">·</span>
                                                    </TableCell>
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
                                                <TableCell key={colCopy.trackId} className="align-top">
                                                    {pair ? (
                                                        <>
                                                            <div className="whitespace-nowrap tabular-nums">
                                                                {cell.text}
                                                            </div>
                                                            <div
                                                                className={cn(
                                                                    'mt-0.5 text-xs',
                                                                    cell.direct ? 'text-ok' : 'text-muted-foreground',
                                                                )}
                                                            >
                                                                {cell.status}
                                                            </div>
                                                        </>
                                                    ) : (
                                                        <span className="text-muted-foreground">Not compared</span>
                                                    )}
                                                </TableCell>
                                            );
                                        })}
                                    </TableRow>
                                ))}
                            </TableBody>
                        </Table>
                    </div>

                    <Separator className="my-4" />
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        Not actually duplicates? Marking as a false positive keeps every file untouched and skips this
                        group from now on.
                    </p>
                </CollapsibleContent>
            </Collapsible>
        </Card>
    );
}
