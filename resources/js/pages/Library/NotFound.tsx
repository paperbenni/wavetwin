import { Link, usePage } from '@inertiajs/react';
import { FolderOpen } from 'lucide-react';
import { HomeBar } from '@/components/shell/HomeBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import { Empty, EmptyContent, EmptyDescription, EmptyHeader, EmptyMedia } from '@/components/ui/empty';
import type { LibraryNotFoundProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

export default function LibraryNotFound() {
    const page = usePage<LibraryNotFoundProps>();
    const authEnabled = Boolean(page.props.auth?.enabled);

    return (
        <PageShell
            maxWidth="library"
            header={<HomeBar authEnabled={authEnabled} maxWidth="library" />}
            mainClassName="flex min-h-[calc(100dvh-4rem)] items-center justify-center"
        >
            <Card className="mx-auto w-full max-w-xl">
                <CardContent>
                    <Empty className="p-0">
                        <EmptyHeader>
                            <EmptyMedia variant="icon">
                                <FolderOpen />
                            </EmptyMedia>
                            <h1 tabIndex={-1} className={pageTitleClass}>
                                Library not found
                            </h1>
                            <EmptyDescription>
                                This library is not on this computer's list. It may have been forgotten, or Wave Twin
                                was started with a different data folder.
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
        </PageShell>
    );
}
