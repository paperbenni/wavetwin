import { Check, Loader2 } from 'lucide-react';
import { ErrorAlert, Panel } from '@/components/Panels';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { formatBitrate, formatBytes, formatDuration, formatScore, joinParts, pluralize } from '@/lib/format';
import type { GroupCopy } from '@/lib/types';
import { cn } from '@/lib/utils';

interface KeeperChooserProps {
    copies: GroupCopy[];
    selectedId: number;
    onSelect: (trackId: number) => void;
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

export function KeeperChooser({
    copies,
    selectedId,
    onSelect,
    valid,
    unmatched,
    scanning,
    pending,
    onReview,
    serverError,
}: KeeperChooserProps) {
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

    return (
        <Panel>
            <div>
                <h2 className="text-[16px] font-semibold">Choose the copy to keep</h2>
                <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">
                    Recommended has the highest quality score. Other copies must match it directly to be removed.
                </p>
            </div>

            <RadioGroup
                value={String(selectedId)}
                onValueChange={(value) => onSelect(Number(value))}
                className="grid gap-2 md:grid-cols-2 xl:grid-cols-3"
                aria-label="Choose the copy to keep"
            >
                {copies.map((copy) => {
                    const selected = copy.trackId === selectedId;
                    const optionId = `keeper-option-${copy.trackId}`;
                    const meta = joinParts([
                        copy.format,
                        formatBitrate(copy.bitrateKbps),
                        formatBytes(copy.sizeBytes),
                        formatDuration(copy.durationSec),
                    ]);

                    return (
                        <Label
                            key={copy.trackId}
                            htmlFor={optionId}
                            className={cn(
                                'flex min-h-[72px] cursor-pointer items-start gap-3 rounded-[10px] border p-3 transition-fast has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring has-[:focus-visible]:ring-offset-2 has-[:focus-visible]:ring-offset-background',
                                selected
                                    ? 'border-primary bg-accent/50 ring-1 ring-primary'
                                    : 'border-border bg-card hover:bg-muted/60',
                            )}
                        >
                            <RadioGroupItem
                                id={optionId}
                                value={String(copy.trackId)}
                                className="mt-0.5 size-5 shrink-0"
                            />
                            <span className="min-w-0 flex-1">
                                <span
                                    className="block text-[14px] font-medium leading-snug line-clamp-2 break-words"
                                    title={copy.filename}
                                >
                                    {copy.filename}
                                </span>
                                <span className="mt-1 block text-[13px] leading-[1.45] text-muted-foreground tnum">
                                    {meta}
                                </span>
                                <span className="mt-1 flex flex-wrap items-center gap-2">
                                    <span className="text-[13px] tnum">Score {formatScore(copy.score?.total)}</span>
                                    {copy.recommended && (
                                        <Badge className="gap-1 rounded-md border-transparent bg-accent px-1.5 py-0.5 text-[11px] font-medium text-accent-foreground">
                                            <Check aria-hidden="true" className="size-3" />
                                            Recommended
                                        </Badge>
                                    )}
                                </span>
                            </span>
                        </Label>
                    );
                })}
            </RadioGroup>

            {serverError && <ErrorAlert className="rounded-xl">{serverError}</ErrorAlert>}

            {scanning && (
                <p
                    id="scan-running-note"
                    className="rounded-lg border border-border bg-muted/60 px-3 py-2 text-[13px] leading-[1.45] text-muted-foreground"
                >
                    A scan is running. You can listen and compare, but removal and false positive changes are available
                    when it finishes.
                </p>
            )}

            <div className="flex flex-col gap-3 border-t border-border pt-4 sm:flex-row sm:items-center sm:justify-between">
                <div className="min-w-0 space-y-2">
                    <p className="text-[14px]">
                        Keeping copy {selectedIndex + 1} of {copies.length}. {otherCount} other{' '}
                        {pluralize(otherCount, 'file')} will move.
                    </p>
                    {!valid && (
                        <p
                            id="keeper-warning"
                            className="rounded-lg border border-quarantine/25 bg-quarantine-soft px-3 py-2 text-[13px] leading-[1.45] text-quarantine"
                        >
                            If you keep this copy, {joinFilenames(unmatched)} cannot be removed with it because{' '}
                            {unmatched.length === 1 ? 'the two do not' : 'they do not'} directly match. Choose a copy
                            that matches all the others, or mark the group as a false positive.
                        </p>
                    )}
                </div>
                <Button
                    type="button"
                    size="lg"
                    onClick={onReview}
                    disabled={disabled}
                    aria-describedby={describedBy || undefined}
                    aria-busy={pending || undefined}
                    className="w-full shrink-0 sm:w-auto"
                >
                    {pending && <Loader2 aria-hidden="true" className="size-4 animate-spin" />}
                    {pending ? 'Opening review...' : reviewLabel}
                </Button>
            </div>
        </Panel>
    );
}
