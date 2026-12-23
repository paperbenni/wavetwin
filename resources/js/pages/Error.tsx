import { Link, usePage } from '@inertiajs/react';
import { CircleAlert, FileQuestion } from 'lucide-react';
import { BrandLockup } from '@/components/Brand';
import { PageShell } from '@/components/shell/PageShell';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardFooter, CardHeader } from '@/components/ui/card';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia } from '@/components/ui/empty';
import type { ErrorProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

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
        <PageShell maxWidth="home" mainClassName="flex min-h-dvh items-center justify-center">
            <div className="flex w-full flex-col gap-6">
                <div className="flex justify-center">
                    <BrandLockup />
                </div>
                {isNotFound ? (
                    <Card className="mx-auto max-w-xl">
                        <CardContent>
                            <Empty className="p-0">
                                <EmptyHeader>
                                    <EmptyMedia variant="icon">
                                        <FileQuestion />
                                    </EmptyMedia>
                                    <h1 tabIndex={-1} className={pageTitleClass}>
                                        Page not found
                                    </h1>
                                    <EmptyDescription>
                                        This page does not exist, or the link is incomplete.
                                    </EmptyDescription>
                                </EmptyHeader>
                                <EmptyContent>
                                    <Button render={<Link href="/" />} className="h-11">
                                        Go to Home
                                    </Button>
                                </EmptyContent>
                            </Empty>
                        </CardContent>
                    </Card>
                ) : (
                    <Card className="mx-auto max-w-xl">
                        <CardHeader>
                            <h1 tabIndex={-1} className={pageTitleClass}>
                                Could not load this page.
                            </h1>
                        </CardHeader>
                        <CardContent>
                            <Alert variant="destructive">
                                <CircleAlert aria-hidden="true" />
                                <AlertDescription>
                                    {message || 'Something went wrong while loading this page.'}
                                </AlertDescription>
                            </Alert>
                        </CardContent>
                        <CardFooter>
                            <Button
                                type="button"
                                variant="outline"
                                onClick={() => window.location.reload()}
                                className="h-11"
                            >
                                Try again
                            </Button>
                        </CardFooter>
                    </Card>
                )}
            </div>
        </PageShell>
    );
}
