import { ChevronRight } from 'lucide-react';
import { Card } from '@/components/ui/card';
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { formatPoints, formatScore } from '@/lib/format';
import type { GroupCopy } from '@/lib/types';

function categoryLabel(label: string, fallback: string): string {
    const match = label.match(/^([^(]+)/);
    const value = match?.[1]?.trim();
    return value || fallback;
}

export function QualityBreakdown({ copies }: { copies: GroupCopy[] }) {
    const categories: string[] = [];
    const seen = new Set<string>();
    let maxComponents = 0;

    for (const copy of copies) {
        const components = copy.score?.components ?? [];
        maxComponents = Math.max(maxComponents, components.length);
        components.forEach((component, index) => {
            const label = categoryLabel(component.label, `Factor ${index + 1}`);
            if (!seen.has(label)) {
                seen.add(label);
                categories.push(label);
            }
        });
    }

    const rows: string[] = categories.length > 0 ? categories : ['Score'];
    const minWidth = `${16 + copies.length * 11}rem`;

    return (
        <Card>
            <Collapsible>
                <CollapsibleTrigger className="group flex min-h-11 w-full items-center gap-2 px-6 py-4 text-left">
                    <ChevronRight
                        aria-hidden="true"
                        className="size-4 shrink-0 text-muted-foreground transition-transform group-aria-expanded:rotate-90"
                    />
                    <span className="min-w-0">
                        <span className="block text-sm font-medium">Quality score breakdown</span>
                        <span className="mt-0.5 block text-sm text-muted-foreground">
                            See how each copy scores for format, bitrate, sample rate and file size.
                        </span>
                    </span>
                </CollapsibleTrigger>
                <CollapsibleContent className="border-t px-6 py-4">
                    <Table style={{ minWidth }}>
                        <TableHeader>
                            <TableRow>
                                <TableHead scope="col" className="min-w-28">
                                    Factor
                                </TableHead>
                                {copies.map((copy, index) => (
                                    <TableHead key={copy.trackId} scope="col" className="min-w-36">
                                        <span className="block">Copy {index + 1}</span>
                                        <span
                                            className="block truncate text-xs font-normal text-muted-foreground"
                                            title={copy.filename}
                                        >
                                            {copy.filename}
                                        </span>
                                    </TableHead>
                                ))}
                            </TableRow>
                        </TableHeader>
                        <TableBody>
                            {rows.map((category, rowIndex) => (
                                <TableRow key={category}>
                                    <TableHead scope="row" className="text-sm font-medium">
                                        {category}
                                    </TableHead>
                                    {copies.map((copy) => {
                                        const components = copy.score?.components ?? [];
                                        const byCategory = components.find(
                                            (component, index) =>
                                                categoryLabel(component.label, `Factor ${index + 1}`) === category,
                                        );
                                        const byIndex = components[rowIndex];
                                        const component = byCategory ?? (categories.length === 0 ? byIndex : undefined);
                                        return (
                                            <TableCell key={copy.trackId} className="text-sm tabular-nums">
                                                {component ? formatPoints(component.points) : '0'}
                                            </TableCell>
                                        );
                                    })}
                                </TableRow>
                            ))}
                            <TableRow>
                                <TableHead scope="row" className="text-sm font-medium">
                                    Total
                                </TableHead>
                                {copies.map((copy) => (
                                    <TableCell key={copy.trackId} className="text-sm font-medium tabular-nums">
                                        {formatScore(copy.score?.total)}
                                    </TableCell>
                                ))}
                            </TableRow>
                        </TableBody>
                    </Table>
                    <span className="sr-only">Highest score is recommended.</span>
                </CollapsibleContent>
            </Collapsible>
        </Card>
    );
}
