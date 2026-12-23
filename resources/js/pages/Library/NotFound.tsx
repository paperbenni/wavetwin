import { Link, usePage } from '@inertiajs/react';
import { MessagePanel } from '@/components/Panels';
import { HomeBar } from '@/components/shell/HomeBar';
import { PageShell } from '@/components/shell/PageShell';
import { buttonVariants } from '@/components/ui/button';
import type { LibraryNotFoundProps } from '@/lib/types';

export default function LibraryNotFound() {
    const page = usePage<LibraryNotFoundProps>();
    const authEnabled = Boolean(page.props.auth?.enabled);

    return (
        <PageShell
            maxWidth="narrow"
            header={<HomeBar authEnabled={authEnabled} maxWidth="narrow" />}
            mainClassName="flex min-h-[calc(100dvh-4rem)] items-center justify-center"
        >
            <div className="w-full">
                <MessagePanel
                    title="Library not found"
                    body="This library is not on this computer's list. It may have been forgotten, or Wave Twin was started with a different data folder."
                    actions={
                        <Link href="/" className={buttonVariants()}>
                            Go to Home
                        </Link>
                    }
                />
            </div>
        </PageShell>
    );
}
