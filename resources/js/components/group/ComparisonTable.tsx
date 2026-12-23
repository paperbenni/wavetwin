import { Check, CircleAlert, Info, Volume2 } from 'lucide-react';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { formatBitrate, formatBytes, formatDuration, formatSampleRate, formatScore, pluralize } from '@/lib/format';
import { copyPath } from '@/lib/group';
import type { GroupCopy } from '@/lib/types';
import { cn } from '@/lib/utils';

interface ComparisonTableProps {
    copies: GroupCopy[];
    selectedId: number;
    onSelect: (trackId: number) => void;
    activeListenId: number;
    valid: boolean;
    unmatched: GroupCopy[];
    scanning: boolean;
    pending: boolean;
    onReview: () => void;
    serverError?: string | null;
}

function joinFilenames(copies: GroupCopy[]): string {
    const names = copies.map((copy) => copy.filename);
    if (names.length <= 1) {
        return names[0] ?? '';
    }
    if (names.length === 2) {
        return `${names[0]} and ${names[1]}`;
    }
    return `${names.slice(0, -1).join(', ')} and ${names[names.length - 1]}`;
}

const propertyRows = [
    { key: 'format', label: 'Format' },
    { key: 'bitrate', label: 'Bitrate' },
    { key: 'sampleRate', label: 'Sample rate' },
    { key: 'size', label: 'Size' },
    { key: 'duration', label: 'Duration' },
    { key: 'score', label: 'Quality score' },
    { key: 'folder', label: 'Folder' },
] as const;

export function ComparisonTable({
    copies,
    selectedId,
    onSelect,
    activeListenId,
    valid,
    unmatched,
    scanning,
    pending,
    onReview,
    serverError,
}: ComparisonTableProps) {
    const selectedIndex = Math.max(
        0,
        copies.findIndex((copy) => copy.trackId === selectedId),
    );
    const otherCount = Math.max(0, copies.length - 1);
    const reviewLabel = `Review removal of ${otherCount} ${pluralize(otherCount, 'file')}`;
    const disabled = !valid || scanning || pending;
    const describedBy = [!valid ? 'keeper-warning' : null, scanning ? 'scan-running-note' : null]
        .filter(Boolean)
        .join(' ');

    const cellValue = (copy: GroupCopy, key: (typeof propertyRows)[number]['key']) => {
        switch (key) {
            case 'format': {
                const format = copy.format || 'Audio';
                const showCodec =
                    Boolean(copy.codec) && copy.codec.trim().toLowerCase() !== format.trim().toLowerCase();
                return (
                    <div className="flex flex-col gap-1">
                        <Badge variant="secondary" className="w-fit">
                            {format}
                        </Badge>
                        {showCodec && <span className="font-mono text-xs text-muted-foreground">{copy.codec}</span>}
                    </div>
                );
            }
            case 'bitrate':
                return <span className="tabular-nums">{formatBitrate(copy.bitrateKbps)}</span>;
            case 'sampleRate':
                return <span className="tabular-nums">{formatSampleRate(copy.sampleRateHz)}</span>;
            case 'size':
                return <span className="tabular-nums">{formatBytes(copy.sizeBytes)}</span>;
            case 'duration':
                return <span className="tabular-nums">{formatDuration(copy.durationSec)}</span>;
            case 'score':
                return <span className="font-medium tabular-nums">{formatScore(copy.score?.total)}</span>;
            case 'folder': {
                const relativeDir = copy.relativeDir?.trim() ?? '';
                return (
                    <span className="block font-mono text-xs break-words text-muted-foreground" title={copyPath(copy)}>
                        {relativeDir || 'In library root'}
                    </span>
                );
            }
        }
    };

    return (
        <Card>
            <CardHeader>
                <CardTitle>Compare copies</CardTitle>
                <CardDescription>
                    Choose the copy to keep. Properties line up across copies so you can compare them at a glance.
                </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
                <RadioGroup
                    value={String(selectedId)}
                    onValueChange={(value) => {
                        if (value !== null) {
                            const next = Number(value);
                            if (Number.isFinite(next)) {
                                onSelect(next);
                            }
                        }
                    }}
                    aria-label="Choose the copy to keep"
                >
                    <Table className="min-w-[40rem]">
                        <TableHeader>
                            <TableRow>
                                <TableHead scope="col" className="w-28 min-w-24 align-top">
                                    Copy
                                </TableHead>
                                {copies.map((copy, index) => {
                                    const selected = copy.trackId === selectedId;
                                    const listening = copy.trackId === activeListenId;
                                    return (
                                        <TableHead
                                            key={copy.trackId}
                                            scope="col"
                                            className={cn(
                                                'min-w-44 align-top whitespace-normal',
                                                selected && 'bg-accent/40',
                                            )}
                                        >
                                            <label className="-m-2 flex cursor-pointer flex-col gap-2 rounded-lg p-2 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring">
                                                <span className="flex items-start gap-2">
                                                    <RadioGroupItem
                                                        value={String(copy.trackId)}
                                                        aria-label={`Keep ${copy.filename}`}
                                                        className="mt-0.5"
                                                    />
                                                    <span className="min-w-0 flex-1">
                                                        <span className="block text-sm leading-snug font-medium break-words text-foreground">
                                                            {copy.filename}
                                                        </span>
                                                        <span className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                                                            <span>Copy {index + 1}</span>
                                                            {copy.recommended && (
                                                                <Badge variant="secondary">
                                                                    <Check
                                                                        aria-hidden="true"
                                                                        data-icon="inline-start"
                                                                        className="text-ok"
                                                                    />
                                                                    Recommended
                                                                </Badge>
                                                            )}
                                                            {listening && (
                                                                <Badge variant="outline">
                                                                    <Volume2
                                                                        aria-hidden="true"
                                                                        data-icon="inline-start"
                                                                    />
                                                                    Listening
                                                                </Badge>
                                                            )}
                                                        </span>
                                                    </span>
                                                </span>
                                            </label>
                                        </TableHead>
                                    );
                                })}
                            </TableRow>
                        </TableHeader>
                        <TableBody>
                            {propertyRows.map((row) => (
                                <TableRow key={row.key}>
                                    <TableHead
                                        scope="row"
                                        className="align-top text-xs font-medium text-muted-foreground"
                                    >
                                        {row.label}
                                    </TableHead>
                                    {copies.map((copy) => (
                                        <TableCell
                                            key={copy.trackId}
                                            className={cn(
                                                'align-top text-sm whitespace-normal',
                                                copy.trackId === selectedId && 'bg-accent/20',
                                            )}
                                        >
                                            {cellValue(copy, row.key)}
                                        </TableCell>
                                    ))}
                                </TableRow>
                            ))}
                        </TableBody>
                    </Table>
                </RadioGroup>

                {serverError && (
                    <Alert variant="destructive">
                        <CircleAlert aria-hidden="true" />
                        <AlertDescription>{serverError}</AlertDescription>
                    </Alert>
                )}

                {scanning && (
                    <Alert id="scan-running-note">
                        <Info aria-hidden="true" />
                        <AlertDescription>
                            A scan is running. You can listen and compare, but removal and false positive changes are
                            available when it finishes.
                        </AlertDescription>
                    </Alert>
                )}

                {!valid && (
                    <Alert id="keeper-warning" className="border-quarantine/30 bg-quarantine-soft text-quarantine">
                        <CircleAlert aria-hidden="true" />
                        <AlertTitle>This copy cannot be kept with the others</AlertTitle>
                        <AlertDescription className="text-quarantine">
                            If you keep this copy, {joinFilenames(unmatched)} cannot be removed with it because{' '}
                            {unmatched.length === 1 ? 'the two do not' : 'they do not'} directly match. Choose a copy
                            that matches all the others, or mark the group as a false positive.
                        </AlertDescription>
                    </Alert>
                )}
            </CardContent>
            <CardFooter className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <p className="min-w-0 text-sm">
                    Keeping copy {selectedIndex + 1} of {copies.length}. {otherCount} other{' '}
                    {pluralize(otherCount, 'file')} will move.
                </p>
                <Button
                    type="button"
                    size="lg"
                    onClick={onReview}
                    disabled={disabled}
                    aria-describedby={describedBy || undefined}
                    aria-busy={pending || undefined}
                    className="h-11 w-full shrink-0 sm:w-auto"
                >
                    {pending && <Spinner aria-hidden="true" data-icon="inline-start" />}
                    {pending ? 'Opening review...' : reviewLabel}
                </Button>
            </CardFooter>
        </Card>
    );
}
