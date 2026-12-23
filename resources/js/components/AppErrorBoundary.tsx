import { CircleAlert } from 'lucide-react';
import { Component, type ErrorInfo, type ReactNode } from 'react';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardFooter, CardHeader } from '@/components/ui/card';
import { pageTitleClass } from '@/lib/utils';

interface Props {
    children: ReactNode;
}

interface State {
    message: string | null;
}

export class AppErrorBoundary extends Component<Props, State> {
    state: State = { message: null };

    static getDerivedStateFromError(error: unknown): State {
        const message =
            error instanceof Error && error.message ? error.message : 'Something went wrong while showing this page.';
        return { message };
    }

    componentDidCatch(error: Error, info: ErrorInfo) {
        console.error('Wave Twin page error', error, info);
    }

    render() {
        if (this.state.message === null) {
            return this.props.children;
        }

        return (
            <main
                id="main"
                className="mx-auto flex min-h-dvh w-full max-w-3xl flex-col justify-center px-4 py-16 sm:px-6"
            >
                <Card>
                    <CardHeader>
                        <h1 className={pageTitleClass}>Could not load this page.</h1>
                    </CardHeader>
                    <CardContent>
                        <Alert variant="destructive" role="alert">
                            <CircleAlert aria-hidden="true" />
                            <AlertDescription className="break-words">{this.state.message}</AlertDescription>
                        </Alert>
                    </CardContent>
                    <CardFooter>
                        <Button variant="outline" onClick={() => window.location.reload()} className="h-11">
                            Try again
                        </Button>
                    </CardFooter>
                </Card>
            </main>
        );
    }
}
