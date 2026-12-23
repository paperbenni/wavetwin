import { Link, usePage } from '@inertiajs/react';
import { ChevronLeft } from 'lucide-react';
import { FolderPicker } from '@/components/home/FolderPicker';
import { HomeBar } from '@/components/shell/HomeBar';
import { PageShell } from '@/components/shell/PageShell';
import { firstError } from '@/lib/inertia';
import type { AddLibraryProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

export default function AddLibrary() {
    const page = usePage<AddLibraryProps>();
    const props = page.props;
    const authEnabled = Boolean(props.auth?.enabled);
    const pathError = firstError(props.errors ?? {}, 'path');

    return (
        <PageShell maxWidth="home" header={<HomeBar authEnabled={authEnabled} maxWidth="home" />}>
            <div className="mx-auto flex max-w-2xl flex-col gap-5">
                <nav aria-label="Breadcrumb">
                    <Link
                        href="/"
                        className="inline-flex min-h-11 items-center gap-1 text-sm text-muted-foreground transition-colors hover:text-foreground"
                    >
                        <ChevronLeft aria-hidden="true" className="size-4" />
                        Libraries
                    </Link>
                </nav>
                <header className="flex flex-col gap-2">
                    <h1 tabIndex={-1} className={pageTitleClass}>
                        Add library
                    </h1>
                    <p className="text-sm leading-relaxed text-muted-foreground sm:text-base">
                        Choose a folder to add as a library. Wave Twin scans it for matching copies, then you can listen
                        and compare before anything moves.
                    </p>
                </header>
                <FolderPicker browse={props.browse} pathError={pathError} />
            </div>
        </PageShell>
    );
}
