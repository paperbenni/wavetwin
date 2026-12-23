import { Link, router, usePage } from '@inertiajs/react';
import { Check, Loader2, ShieldCheck } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Disclosure } from '@/components/Disclosure';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { ErrorAlert, MessagePanel, Panel } from '@/components/Panels';
import { ReviewBar } from '@/components/shell/ReviewBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button, buttonVariants } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Separator } from '@/components/ui/separator';
import { countLabel, ensureNotMovedNotice, formatBytes, formatTime, joinParts, pluralize } from '@/lib/format';
import { firstError, getLibraryError, isScanActive } from '@/lib/inertia';
import type { CopySummary, PlanGroup, ReviewProps } from '@/lib/types';
import { cn } from '@/lib/utils';

const FAILURE_MESSAGES: Record<string, string> = {
    phrase_mismatch: 'The confirmation phrase did not match, so nothing was moved.',
    scan_running:
        'A scan started while you were reviewing, so nothing was moved. Wait for the scan to finish, then open the group again.',
    group_changed: 'The duplicate group changed since this review was prepared, so nothing was moved.',
    file_missing: 'A file in this review is no longer in the library, so nothing was moved.',
    file_changed: 'A file changed since this review was prepared, so nothing was moved.',
    fingerprint_changed: 'A file no longer matches its acoustic fingerprint, so nothing was moved.',
    io_error: 'A folder error stopped the move before any file was changed.',
    plan_expired: 'This review expired before it was confirmed. Nothing was moved.',
    plan_used: 'This review was already completed or cancelled. Nothing more will move from this page.',
    plan_missing: 'This review could no longer be found. Nothing was moved.',
};

function copyMeta(copy: CopySummary, includeFormat: boolean): string {
    return joinParts([copy.relativeDir, includeFormat ? copy.format : null, formatBytes(copy.sizeBytes ?? 0)]);
}

function RemovalRow({ copy }: { copy: CopySummary }) {
    return (
        <div className="min-w-0">
            <div className="break-words text-[14px] font-medium leading-snug">{copy.filename}</div>
            <div className="mt-0.5 break-words text-[13px] leading-[1.45] text-muted-foreground">
                {copyMeta(copy, false)}
            </div>
        </div>
    );
}

export default function LibraryReview() {
    const page = usePage<ReviewProps>();
    const props = page.props;
    const library = props.library ?? null;
    const scan = props.scan ?? null;
    const plan = props.plan ?? null;
    const failure = props.failure ?? null;
    const unavailable = props.unavailable ?? null;
    const libraryId = library?.id ?? '';
    const libraryHref = libraryId ? `/libraries/${libraryId}` : '/';
    const libraryError = getLibraryError(props as Record<string, unknown>);
    const scanning = isScanActive(scan);
    const errors = props.errors ?? {};

    const phrase = plan?.phrase ?? '';
    const groupsList: PlanGroup[] = plan?.groups ?? [];
    const removalCount =
        plan?.removalCount ?? groupsList.reduce((total, group) => total + (group.removals?.length ?? 0), 0);
    const totalBytes = plan?.totalBytes ?? 0;
    const trashRoot = plan?.trashRoot ?? plan?.trash_root ?? '';
    const expiresAt = plan?.expiresAt ?? plan?.expires_at ?? '';
    const bulk = plan?.bulk ?? groupsList.length > 1;
    const skipped = plan?.skipped ?? [];

    const [phraseInput, setPhraseInput] = useState('');
    const [submitting, setSubmitting] = useState(false);
    const submitInFlight = useRef(false);
    const phraseMatches = phrase.length > 0 && phraseInput === phrase;
    const canSubmit = phraseMatches && !submitting && !scanning;
    const serverPhraseError = firstError(errors, 'phrase');
    const expiresLabel = expiresAt ? formatTime(expiresAt) : '';

    useEffect(() => {
        setPhraseInput('');
    }, [plan?.token]);

    const closedPlanFailure = failure?.code === 'plan_used';
    const focusKey = failure
        ? `failure:${failure.code ?? ''}:${failure.message ?? ''}`
        : plan
          ? `plan:${plan.token}`
          : `unavailable:${unavailable?.code ?? 'missing'}`;

    useEffect(() => {
        const target = document.getElementById(failure && !closedPlanFailure ? 'review-failure-alert' : 'review-title');
        if (target instanceof HTMLElement) {
            target.focus({ preventScroll: true });
        }
    }, [focusKey, failure, closedPlanFailure]);

    const submitConfirm = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!plan || !libraryId || !canSubmit || submitInFlight.current) {
            return;
        }

        submitInFlight.current = true;
        setSubmitting(true);
        router.post(
            `/libraries/${libraryId}/removals/${plan.token}`,
            { phrase: phraseInput },
            {
                preserveScroll: true,
                onStart: () => setSubmitting(true),
                onFinish: () => {
                    submitInFlight.current = false;
                    setSubmitting(false);
                },
            },
        );
    };

    const header = <ReviewBar library={library} busy={submitting} maxWidth="review" />;

    if (libraryError) {
        return (
            <PageShell
                maxWidth="review"
                focusHeading={false}
                header={<ReviewBar library={library} maxWidth="review" />}
            >
                <LibraryOpenError message={libraryError} />
            </PageShell>
        );
    }

    const closedReview = (
        <PageShell maxWidth="review" focusHeading={false} header={header}>
            <div className="mx-auto max-w-xl">
                <MessagePanel
                    id="review-title"
                    title="This review is already closed"
                    body="It was completed or cancelled, and nothing more will move from this page."
                    actions={
                        <>
                            <Link href={libraryHref} className={buttonVariants()}>
                                Back to library
                            </Link>
                            <Link href={`${libraryHref}/removed`} className={buttonVariants({ variant: 'ghost' })}>
                                View Recently removed
                            </Link>
                        </>
                    }
                />
            </div>
        </PageShell>
    );

    // Failure state: the server rejected the confirmation and consumed the token.
    // A used token may follow an earlier successful confirmation, so it must not
    // claim files were not moved.
    if (failure) {
        if (failure.code === 'plan_used') {
            return closedReview;
        }
        const mapped = failure.code ? FAILURE_MESSAGES[failure.code] : undefined;
        const message = ensureNotMovedNotice(mapped ?? failure.message, 'The removal could not be completed.');

        return (
            <PageShell maxWidth="review" focusHeading={false} header={header}>
                <Panel padded={false} className="mx-auto max-w-xl items-center gap-4 px-5 py-10 text-center sm:px-8">
                    <div className="space-y-1">
                        <h1 id="review-title" tabIndex={-1} className="page-title focus-target">
                            Files were not moved
                        </h1>
                    </div>
                    <ErrorAlert
                        id="review-failure-alert"
                        tabIndex={-1}
                        role="alert"
                        className="focus-target w-full rounded-xl text-left"
                    >
                        {message}
                    </ErrorAlert>
                    <p className="max-w-md text-[14px] leading-relaxed text-muted-foreground">
                        No files were moved or changed. The review is now closed. Open the group again to start a new
                        review.
                    </p>
                    <div className="mt-1 flex w-full flex-col items-center justify-center gap-2 sm:flex-row">
                        <Link href={libraryHref} className={cn(buttonVariants(), 'w-full sm:w-auto')}>
                            Back to library
                        </Link>
                        <Link
                            href={`${libraryHref}/removed`}
                            className={cn(buttonVariants({ variant: 'ghost' }), 'w-full sm:w-auto')}
                        >
                            View Recently removed
                        </Link>
                    </div>
                </Panel>
            </PageShell>
        );
    }

    if (!plan) {
        const code = unavailable?.code ?? 'plan_missing';

        if (code === 'no_eligible') {
            return (
                <PageShell maxWidth="review" focusHeading={false} header={header}>
                    <div className="space-y-5">
                        <h1 id="review-title" tabIndex={-1} className="page-title focus-target">
                            Review removal
                        </h1>
                        <MessagePanel
                            as="h2"
                            titleClassName="text-[18px] font-semibold"
                            title="Nothing to review right now"
                            body="No group has a clear recommended keeper that can be handled in one step. Open a duplicate group to choose a keeper yourself."
                            actions={
                                <Link href={libraryHref} className={buttonVariants()}>
                                    Back to library
                                </Link>
                            }
                        />
                    </div>
                </PageShell>
            );
        }

        if (code === 'plan_expired') {
            return (
                <PageShell maxWidth="review" focusHeading={false} header={header}>
                    <div className="mx-auto max-w-xl">
                        <MessagePanel
                            id="review-title"
                            title="This review has expired"
                            body="Removal reviews are valid for 15 minutes. Nothing was moved. Open the group again to start a new review."
                            actions={
                                <Link href={libraryHref} className={buttonVariants()}>
                                    Back to library
                                </Link>
                            }
                        />
                    </div>
                </PageShell>
            );
        }

        if (code === 'plan_used') {
            return closedReview;
        }

        if (code === 'scan_running') {
            return (
                <PageShell maxWidth="review" focusHeading={false} header={header}>
                    <div className="mx-auto max-w-xl">
                        <MessagePanel
                            id="review-title"
                            title="A scan is running"
                            body="Wait for the scan to finish, then review removal from the library. Nothing was moved."
                            actions={
                                <Link href={libraryHref} className={buttonVariants()}>
                                    Back to library
                                </Link>
                            }
                        />
                    </div>
                </PageShell>
            );
        }

        return (
            <PageShell maxWidth="review" focusHeading={false} header={header}>
                <div className="mx-auto max-w-xl">
                    <MessagePanel
                        id="review-title"
                        title="This review is no longer available"
                        body={
                            unavailable?.message ||
                            'The link may be incomplete, or the review expired or was already used. Nothing was moved.'
                        }
                        actions={
                            <Link href={libraryHref} className={buttonVariants()}>
                                Back to library
                            </Link>
                        }
                    />
                </div>
            </PageShell>
        );
    }

    const lede = bulk
        ? `${groupsList.length} recommended ${pluralize(groupsList.length, 'keeper')} stay. ${removalCount} extra ${pluralize(removalCount, 'file')} from ${groupsList.length} ${pluralize(groupsList.length, 'group')} will move to quarantine.`
        : `${countLabel(removalCount, 'file')} from this group will move to quarantine. The copy you keep stays.`;

    const helperText = phraseMatches
        ? 'Phrase matches.'
        : phraseInput.length > 0
          ? 'Phrase does not match yet.'
          : 'Type the exact phrase to enable the button.';

    const describedBy = ['phrase-helper', serverPhraseError ? 'phrase-error' : null, scanning ? 'scan-note' : null]
        .filter(Boolean)
        .join(' ');

    return (
        <PageShell maxWidth="review" focusHeading={false} header={header}>
            <div className="space-y-5 sm:space-y-6">
                <header className="space-y-2">
                    <h1 id="review-title" tabIndex={-1} className="page-title focus-target">
                        Review removal
                    </h1>
                    <p className="text-[14px] leading-relaxed text-muted-foreground sm:text-[15px]">{lede}</p>
                </header>

                <div className="grid gap-4 sm:gap-6 lg:grid-cols-[minmax(0,1fr)_340px] lg:items-start">
                    <div className="min-w-0 space-y-4 sm:space-y-6 lg:col-start-1 lg:row-start-1">
                        <Panel>
                            <h2 className="text-[13px] font-medium text-muted-foreground">Keeping</h2>
                            <ul className="space-y-4">
                                {groupsList.map((group, index) => (
                                    <li
                                        key={`${group.keeper.trackId}-${index}`}
                                        className={cn(index > 0 && 'border-t border-border pt-4')}
                                    >
                                        {bulk && (
                                            <p className="mb-1 text-[12px] text-muted-foreground">
                                                Group {index + 1} of {groupsList.length}
                                            </p>
                                        )}
                                        <div className="flex items-start gap-2">
                                            <Check aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-ok" />
                                            <div className="min-w-0">
                                                <div className="break-words text-[15px] font-semibold leading-snug">
                                                    {group.keeper.filename}
                                                </div>
                                                <div className="mt-0.5 break-words text-[13px] leading-[1.45] text-muted-foreground">
                                                    {copyMeta(group.keeper, true)}
                                                </div>
                                            </div>
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        </Panel>

                        <Panel>
                            <h2 className="text-[16px] font-semibold">
                                Moving to quarantine ({countLabel(removalCount, 'file')})
                            </h2>
                            {bulk ? (
                                <div className="divide-y divide-border">
                                    {groupsList.map((group, index) => (
                                        <div
                                            key={`${group.keeper.trackId}-${index}`}
                                            className="py-4 first:pt-0 last:pb-0"
                                        >
                                            <p className="flex items-center gap-1.5 text-[13px] text-muted-foreground">
                                                <Check aria-hidden="true" className="size-3.5 shrink-0" />
                                                <span className="min-w-0 truncate" title={group.keeper.filename}>
                                                    Keeping {group.keeper.filename}
                                                </span>
                                            </p>
                                            <div className="mt-3 space-y-3">
                                                {(group.removals ?? []).map((copy) => (
                                                    <RemovalRow key={copy.trackId} copy={copy} />
                                                ))}
                                            </div>
                                        </div>
                                    ))}
                                </div>
                            ) : (
                                <div className="space-y-3">
                                    {(groupsList[0]?.removals ?? []).map((copy) => (
                                        <RemovalRow key={copy.trackId} copy={copy} />
                                    ))}
                                </div>
                            )}
                        </Panel>
                    </div>

                    <aside className="min-w-0 lg:sticky lg:top-24 lg:col-start-2 lg:row-span-2 lg:row-start-1 lg:self-start">
                        <Panel className="gap-4">
                            <h2 className="text-[16px] font-semibold">Confirm</h2>
                            <p className="text-[20px] font-semibold leading-tight tnum">
                                {countLabel(removalCount, 'file')} · {formatBytes(totalBytes)}
                            </p>

                            <div className="space-y-1">
                                <p className="text-[13px] font-medium text-muted-foreground">Destination</p>
                                <p className="text-[13px] leading-[1.45]">
                                    <span className="font-mono">.wavetwin/trash</span> inside this library
                                </p>
                                {trashRoot && (
                                    <p className="font-mono text-[12px] leading-[1.5] text-muted-foreground wrap-anywhere">
                                        {trashRoot}
                                    </p>
                                )}
                            </div>

                            <p className="flex items-start gap-2 text-[13px] leading-[1.45] text-muted-foreground">
                                <ShieldCheck aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-primary" />
                                <span>Nothing is deleted. You can restore these files from Recently removed.</span>
                            </p>

                            <Separator />

                            <form onSubmit={submitConfirm} className="space-y-3" noValidate>
                                <div className="space-y-1.5">
                                    <Label htmlFor="confirm-phrase" className="text-[13px] leading-relaxed">
                                        Type{' '}
                                        <code className="rounded bg-muted px-1 py-0.5 font-mono text-[12px] text-foreground">
                                            {phrase}
                                        </code>{' '}
                                        to confirm
                                    </Label>
                                    <Input
                                        id="confirm-phrase"
                                        name="phrase"
                                        value={phraseInput}
                                        onChange={(event) => setPhraseInput(event.target.value)}
                                        readOnly={submitting}
                                        autoCapitalize="none"
                                        autoCorrect="off"
                                        spellCheck={false}
                                        autoComplete="off"
                                        placeholder={phrase}
                                        aria-describedby={describedBy}
                                        aria-invalid={Boolean(serverPhraseError)}
                                        className="h-11 text-base sm:font-mono sm:text-[14px]"
                                    />
                                    <p
                                        id="phrase-helper"
                                        aria-live="polite"
                                        className={cn(
                                            'text-[13px] leading-[1.45]',
                                            phraseMatches ? 'flex items-center gap-1 text-ok' : 'text-muted-foreground',
                                        )}
                                    >
                                        {phraseMatches && <Check aria-hidden="true" className="size-4 shrink-0" />}
                                        {helperText}
                                    </p>
                                    {serverPhraseError && (
                                        <p
                                            id="phrase-error"
                                            role="alert"
                                            className="text-[13px] leading-[1.45] text-destructive"
                                        >
                                            {serverPhraseError}
                                        </p>
                                    )}
                                </div>

                                {scanning && (
                                    <p
                                        id="scan-note"
                                        className="rounded-lg border border-border bg-muted/60 px-3 py-2 text-[13px] leading-[1.45] text-muted-foreground"
                                    >
                                        A scan is running. Removal is available when it finishes.
                                    </p>
                                )}

                                <Button
                                    type="submit"
                                    size="lg"
                                    variant={phraseMatches && !scanning ? 'destructive' : 'secondary'}
                                    disabled={!canSubmit}
                                    aria-busy={submitting || undefined}
                                    aria-describedby={describedBy}
                                    className="h-12 w-full"
                                >
                                    {submitting && <Loader2 aria-hidden="true" className="size-4 animate-spin" />}
                                    {submitting
                                        ? 'Moving files...'
                                        : `Move ${countLabel(removalCount, 'file')} to quarantine`}
                                </Button>

                                {expiresLabel && (
                                    <p className="text-[12px] leading-[1.45] text-muted-foreground">
                                        Expires at {expiresLabel}.
                                    </p>
                                )}
                            </form>
                        </Panel>
                    </aside>

                    {bulk && skipped.length > 0 && (
                        <div className="min-w-0 lg:col-start-1 lg:row-start-2">
                            <Disclosure title={`Skipped groups (${skipped.length})`}>
                                <ul className="space-y-1.5 text-muted-foreground">
                                    {skipped.map((item, index) => (
                                        <li key={`${item.title}-${index}`}>
                                            <span className="font-medium text-foreground">{item.title}</span>:{' '}
                                            {item.reason}
                                        </li>
                                    ))}
                                </ul>
                            </Disclosure>
                        </div>
                    )}
                </div>
            </div>
        </PageShell>
    );
}
