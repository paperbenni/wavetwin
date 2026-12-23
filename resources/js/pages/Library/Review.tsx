import { Link, router, usePage } from '@inertiajs/react';
import { Archive, Check, CircleAlert, Info, ShieldCheck } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { Disclosure } from '@/components/Disclosure';
import { FileRow, FileStatusBadge } from '@/components/FileRow';
import { LibraryOpenError } from '@/components/LibraryOpenError';
import { ReviewBar } from '@/components/shell/ReviewBar';
import { PageShell } from '@/components/shell/PageShell';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyTitle } from '@/components/ui/empty';
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import { Separator } from '@/components/ui/separator';
import { Spinner } from '@/components/ui/spinner';
import { countLabel, ensureNotMovedNotice, formatBytes, formatTime, joinParts, pluralize } from '@/lib/format';
import { firstError, getLibraryError, isScanActive } from '@/lib/inertia';
import type { CopySummary, PlanGroup, ReviewProps } from '@/lib/types';
import { cn, pageTitleClass } from '@/lib/utils';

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

function KeepingBadge() {
    return <FileStatusBadge label="Keeping" icon={Check} variant="secondary" iconClassName="text-ok" />;
}

function RemovalFileRow({ copy }: { copy: CopySummary }) {
    return (
        <FileRow
            filename={copy.filename}
            meta={copyMeta(copy, false)}
            badge={<FileStatusBadge label="Moving" icon={Archive} variant="outline" iconClassName="text-quarantine" />}
        />
    );
}

function GroupLabel({ index, total, title }: { index: number; total: number; title?: string }) {
    return (
        <p className="text-xs font-medium text-muted-foreground">
            Group {index + 1} of {total}
            {title ? ` · ${title}` : ''}
        </p>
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
                <Card>
                    <CardHeader>
                        <h1 id="review-title" tabIndex={-1} className={cn(pageTitleClass, 'text-2xl sm:text-3xl')}>
                            This review is already closed
                        </h1>
                    </CardHeader>
                    <CardContent>
                        <p className="text-sm leading-relaxed text-muted-foreground">
                            It was completed or cancelled, and nothing more will move from this page.
                        </p>
                    </CardContent>
                    <CardFooter className="flex flex-col gap-2 sm:flex-row">
                        <Button render={<Link href={libraryHref} />} className="h-11 w-full sm:w-auto">
                            Back to library
                        </Button>
                        <Button
                            render={<Link href={`${libraryHref}/removed`} />}
                            variant="ghost"
                            className="h-11 w-full sm:w-auto"
                        >
                            View Recently removed
                        </Button>
                    </CardFooter>
                </Card>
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
                <Card className="mx-auto max-w-xl">
                    <CardHeader className="items-center text-center">
                        <h1 id="review-title" tabIndex={-1} className={cn(pageTitleClass, 'text-2xl sm:text-3xl')}>
                            Files were not moved
                        </h1>
                    </CardHeader>
                    <CardContent className="flex flex-col items-center gap-4 text-center">
                        <Alert
                            id="review-failure-alert"
                            tabIndex={-1}
                            variant="destructive"
                            className="w-full text-left outline-none"
                        >
                            <CircleAlert aria-hidden="true" />
                            <AlertDescription>{message}</AlertDescription>
                        </Alert>
                        <p className="max-w-md text-sm leading-relaxed text-muted-foreground">
                            No files were moved or changed. The review is now closed. Open the group again to start a
                            new review.
                        </p>
                    </CardContent>
                    <CardFooter className="flex flex-col items-center justify-center gap-2 sm:flex-row">
                        <Button render={<Link href={libraryHref} />} className="h-11 w-full sm:w-auto">
                            Back to library
                        </Button>
                        <Button
                            render={<Link href={`${libraryHref}/removed`} />}
                            variant="ghost"
                            className="h-11 w-full sm:w-auto"
                        >
                            View Recently removed
                        </Button>
                    </CardFooter>
                </Card>
            </PageShell>
        );
    }

    if (!plan) {
        const code = unavailable?.code ?? 'plan_missing';

        if (code === 'no_eligible') {
            return (
                <PageShell maxWidth="review" focusHeading={false} header={header}>
                    <div className="flex flex-col gap-5">
                        <h1 id="review-title" tabIndex={-1} className={pageTitleClass}>
                            Review removal
                        </h1>
                        <Card>
                            <CardContent>
                                <Empty className="p-0">
                                    <EmptyHeader>
                                        <EmptyTitle className="text-lg font-medium">
                                            Nothing to review right now
                                        </EmptyTitle>
                                        <EmptyDescription>
                                            No group has a clear recommended keeper that can be handled in one step.
                                            Open a duplicate group to choose a keeper yourself.
                                        </EmptyDescription>
                                    </EmptyHeader>
                                    <EmptyContent>
                                        <Button render={<Link href={libraryHref} />} className="h-11">
                                            Back to library
                                        </Button>
                                    </EmptyContent>
                                </Empty>
                            </CardContent>
                        </Card>
                    </div>
                </PageShell>
            );
        }

        if (code === 'plan_expired') {
            return (
                <PageShell maxWidth="review" focusHeading={false} header={header}>
                    <div className="mx-auto max-w-xl">
                        <Card>
                            <CardHeader>
                                <h1
                                    id="review-title"
                                    tabIndex={-1}
                                    className={cn(pageTitleClass, 'text-2xl sm:text-3xl')}
                                >
                                    This review has expired
                                </h1>
                            </CardHeader>
                            <CardContent>
                                <p className="text-sm leading-relaxed text-muted-foreground">
                                    Removal reviews are valid for 15 minutes. Nothing was moved. Open the group again to
                                    start a new review.
                                </p>
                            </CardContent>
                            <CardFooter>
                                <Button render={<Link href={libraryHref} />} className="h-11 w-full sm:w-auto">
                                    Back to library
                                </Button>
                            </CardFooter>
                        </Card>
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
                        <Card>
                            <CardHeader>
                                <h1
                                    id="review-title"
                                    tabIndex={-1}
                                    className={cn(pageTitleClass, 'text-2xl sm:text-3xl')}
                                >
                                    A scan is running
                                </h1>
                            </CardHeader>
                            <CardContent>
                                <p className="text-sm leading-relaxed text-muted-foreground">
                                    Wait for the scan to finish, then review removal from the library. Nothing was
                                    moved.
                                </p>
                            </CardContent>
                            <CardFooter>
                                <Button render={<Link href={libraryHref} />} className="h-11 w-full sm:w-auto">
                                    Back to library
                                </Button>
                            </CardFooter>
                        </Card>
                    </div>
                </PageShell>
            );
        }

        return (
            <PageShell maxWidth="review" focusHeading={false} header={header}>
                <div className="mx-auto max-w-xl">
                    <Card>
                        <CardHeader>
                            <h1 id="review-title" tabIndex={-1} className={cn(pageTitleClass, 'text-2xl sm:text-3xl')}>
                                This review is no longer available
                            </h1>
                        </CardHeader>
                        <CardContent>
                            <p className="text-sm leading-relaxed text-muted-foreground">
                                {unavailable?.message ||
                                    'The link may be incomplete, or the review expired or was already used. Nothing was moved.'}
                            </p>
                        </CardContent>
                        <CardFooter>
                            <Button render={<Link href={libraryHref} />} className="h-11 w-full sm:w-auto">
                                Back to library
                            </Button>
                        </CardFooter>
                    </Card>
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
            <div className="flex flex-col gap-5 sm:gap-6">
                <header className="flex flex-col gap-2">
                    <h1 id="review-title" tabIndex={-1} className={pageTitleClass}>
                        Review removal
                    </h1>
                    <p className="text-sm leading-relaxed text-muted-foreground sm:text-base">{lede}</p>
                </header>

                <div className="grid gap-4 sm:gap-6 lg:grid-cols-[minmax(0,1fr)_360px] lg:items-start">
                    <div className="flex min-w-0 flex-col gap-4 sm:gap-6 lg:col-start-1 lg:row-start-1">
                        <Card>
                            <CardHeader>
                                <CardTitle>Keeping</CardTitle>
                                <CardDescription>
                                    {groupsList.length === 1
                                        ? 'The copy that stays in the library.'
                                        : `The ${countLabel(groupsList.length, 'keeper')} that stay in the library.`}
                                </CardDescription>
                            </CardHeader>
                            <CardContent className="flex flex-col gap-4">
                                {groupsList.map((group, index) => (
                                    <div key={`${group.keeper.trackId}-${index}`} className="flex flex-col gap-3">
                                        {index > 0 && <Separator />}
                                        {bulk && (
                                            <GroupLabel
                                                index={index}
                                                total={groupsList.length}
                                                title={
                                                    group.title && group.title !== group.keeper.filename
                                                        ? group.title
                                                        : undefined
                                                }
                                            />
                                        )}
                                        <FileRow
                                            filename={group.keeper.filename}
                                            meta={copyMeta(group.keeper, true)}
                                            badge={<KeepingBadge />}
                                        />
                                    </div>
                                ))}
                            </CardContent>
                        </Card>

                        <Card>
                            <CardHeader>
                                <CardTitle>Moving to quarantine ({countLabel(removalCount, 'file')})</CardTitle>
                                <CardDescription>
                                    These files move to the quarantine folder inside this library, so they can be
                                    restored later.
                                </CardDescription>
                            </CardHeader>
                            <CardContent className="flex flex-col gap-4">
                                {bulk ? (
                                    groupsList.map((group, index) => (
                                        <div key={`${group.keeper.trackId}-${index}`} className="flex flex-col gap-3">
                                            {index > 0 && <Separator />}
                                            <div className="flex flex-wrap items-baseline justify-between gap-2">
                                                <GroupLabel
                                                    index={index}
                                                    total={groupsList.length}
                                                    title={
                                                        group.title && group.title !== group.keeper.filename
                                                            ? group.title
                                                            : undefined
                                                    }
                                                />
                                                <span className="text-xs text-muted-foreground tabular-nums">
                                                    {countLabel((group.removals ?? []).length, 'file')} moving
                                                </span>
                                            </div>
                                            <FileRow
                                                filename={group.keeper.filename}
                                                meta={copyMeta(group.keeper, true)}
                                                badge={<KeepingBadge />}
                                            />
                                            <div className="flex flex-col gap-3">
                                                {(group.removals ?? []).map((copy) => (
                                                    <RemovalFileRow key={copy.trackId} copy={copy} />
                                                ))}
                                            </div>
                                        </div>
                                    ))
                                ) : (
                                    <div className="flex flex-col gap-3">
                                        {(groupsList[0]?.removals ?? []).map((copy) => (
                                            <RemovalFileRow key={copy.trackId} copy={copy} />
                                        ))}
                                    </div>
                                )}
                            </CardContent>
                        </Card>
                    </div>

                    <aside className="min-w-0 lg:sticky lg:top-24 lg:col-start-2 lg:row-span-2 lg:row-start-1 lg:self-start">
                        <Card>
                            <CardHeader>
                                <CardTitle>Confirm</CardTitle>
                            </CardHeader>
                            <CardContent className="flex flex-col gap-4">
                                <p className="text-xl leading-tight font-semibold tabular-nums">
                                    {countLabel(removalCount, 'file')} · {formatBytes(totalBytes)}
                                </p>

                                <div className="flex flex-col gap-1">
                                    <p className="text-xs font-medium text-muted-foreground">Destination</p>
                                    <p className="text-sm leading-relaxed">
                                        <span className="font-mono">.wavetwin/trash</span> inside this library
                                    </p>
                                    {trashRoot && (
                                        <p className="font-mono text-xs leading-relaxed break-all text-muted-foreground">
                                            {trashRoot}
                                        </p>
                                    )}
                                </div>

                                <Alert>
                                    <ShieldCheck aria-hidden="true" />
                                    <AlertDescription>
                                        Nothing is deleted. You can restore these files from Recently removed.
                                    </AlertDescription>
                                </Alert>

                                <Separator />

                                <form onSubmit={submitConfirm} noValidate>
                                    <FieldGroup>
                                        <Field data-invalid={Boolean(serverPhraseError)}>
                                            <FieldLabel htmlFor="confirm-phrase" className="leading-relaxed">
                                                Type{' '}
                                                <code className="rounded bg-muted px-1 py-0.5 font-mono text-xs text-foreground">
                                                    {phrase}
                                                </code>{' '}
                                                to confirm
                                            </FieldLabel>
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
                                                className="h-11 font-mono"
                                            />
                                            <FieldDescription
                                                id="phrase-helper"
                                                aria-live="polite"
                                                className={cn(phraseMatches && 'flex items-center gap-1 text-ok')}
                                            >
                                                {phraseMatches && (
                                                    <Check aria-hidden="true" className="size-4 shrink-0" />
                                                )}
                                                {helperText}
                                            </FieldDescription>
                                            {serverPhraseError && (
                                                <FieldError id="phrase-error">{serverPhraseError}</FieldError>
                                            )}
                                        </Field>
                                    </FieldGroup>

                                    {scanning && (
                                        <Alert id="scan-note" className="mt-4">
                                            <Info aria-hidden="true" />
                                            <AlertDescription>
                                                A scan is running. Removal is available when it finishes.
                                            </AlertDescription>
                                        </Alert>
                                    )}

                                    <Button
                                        type="submit"
                                        size="lg"
                                        variant={phraseMatches && !scanning ? 'destructive' : 'secondary'}
                                        disabled={!canSubmit}
                                        aria-busy={submitting || undefined}
                                        aria-describedby={describedBy}
                                        className="mt-4 h-11 w-full"
                                    >
                                        {submitting && <Spinner aria-hidden="true" data-icon="inline-start" />}
                                        {submitting
                                            ? 'Moving files...'
                                            : `Move ${countLabel(removalCount, 'file')} to quarantine`}
                                    </Button>

                                    {expiresLabel && (
                                        <p className="mt-3 text-xs leading-relaxed text-muted-foreground">
                                            Expires at {expiresLabel}.
                                        </p>
                                    )}
                                </form>
                            </CardContent>
                        </Card>
                    </aside>

                    {bulk && skipped.length > 0 && (
                        <div className="min-w-0 lg:col-start-1 lg:row-start-2">
                            <Disclosure title={`Skipped groups (${skipped.length})`}>
                                <ul className="flex flex-col gap-2 text-muted-foreground">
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
