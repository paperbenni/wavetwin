import { Link, usePage } from '@inertiajs/react';
import { BrandLockup } from '@/components/Brand';
import { ErrorAlert, MessagePanel, Panel } from '@/components/Panels';
import { PageShell } from '@/components/shell/PageShell';
import { Button, buttonVariants } from '@/components/ui/button';
import type { ErrorProps } from '@/lib/types';

export default function ErrorPage() {
    const page = usePage<ErrorProps>();
    const props = page.props;
    const rawError = props.error;
    let status = 404;
    let message = '';

    if (typeof rawError === 'object' && rawError !== null) {
        if (typeof rawError.status === 'number') {
            status = rawError.status;
        }
        if (typeof rawError.message === 'string') {
            message = rawError.message;
        }
    } else if (typeof rawError === 'string') {
        message = rawError;
    }

    if (typeof props.status === 'number') {
        status = props.status;
    }
    if (typeof props.message === 'string' && props.message.trim()) {
        message = props.message;
    }

    const isNotFound = status === 404;

    return (
        <PageShell maxWidth="narrow" mainClassName="flex min-h-dvh items-center justify-center">
            <div className="w-full space-y-6">
                <div className="flex justify-center">
                    <BrandLockup />
                </div>
                {isNotFound ? (
                    <MessagePanel
                        title="Page not found"
                        body="This page does not exist, or the link is incomplete."
                        actions={
                            <Link href="/" className={buttonVariants()}>
                                Go to Home
                            </Link>
                        }
                    />
                ) : (
                    <Panel className="gap-4">
                        <h1 tabIndex={-1} className="page-title focus-target">
                            Could not load this page.
                        </h1>
                        <ErrorAlert className="rounded-xl">
                            {message || 'Something went wrong while loading this page.'}
                        </ErrorAlert>
                        <div>
                            <Button type="button" variant="outline" onClick={() => window.location.reload()}>
                                Try again
                            </Button>
                        </div>
                    </Panel>
                )}
            </div>
        </PageShell>
    );
}
