import { CircleAlert } from 'lucide-react';
import { Component, type ErrorInfo, type ReactNode } from 'react';
import { Button } from '@/components/ui/button';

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
                <div className="rounded-xl border border-border bg-card p-5 sm:p-6">
                    <div role="alert" className="flex items-start gap-3">
                        <CircleAlert aria-hidden="true" className="mt-0.5 size-5 shrink-0 text-destructive" />
                        <div className="min-w-0">
                            <h1 className="text-[18px] font-semibold">Could not load this page.</h1>
                            <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground break-words">
                                {this.state.message}
                            </p>
                        </div>
                    </div>
                    <div className="mt-4">
                        <Button variant="outline" onClick={() => window.location.reload()}>
                            Try again
                        </Button>
                    </div>
                </div>
            </main>
        );
    }
}
