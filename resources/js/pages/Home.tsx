import { Link, usePage } from '@inertiajs/react';
import { Plus } from 'lucide-react';
import { RecentLibraries } from '@/components/home/RecentLibraries';
import { HomeBar } from '@/components/shell/HomeBar';
import { PageShell } from '@/components/shell/PageShell';
import { Button } from '@/components/ui/button';
import type { HomeProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

export default function Home() {
    const page = usePage<HomeProps>();
    const props = page.props;
    const libraries = props.libraries ?? [];
    const authEnabled = Boolean(props.auth?.enabled);

    return (
        <PageShell maxWidth="home" header={<HomeBar authEnabled={authEnabled} maxWidth="home" />}>
            <div className="flex flex-col gap-6 sm:gap-8">
                <header className="flex flex-col gap-4 sm:flex-row sm:items-end sm:justify-between">
                    <div className="max-w-2xl">
                        <h1 tabIndex={-1} className={pageTitleClass}>
                            Libraries
                        </h1>
                        <p className="mt-2 text-sm leading-relaxed text-muted-foreground sm:text-base">
                            Add a music folder as a library, listen to matching copies side by side, and move the extras
                            to a quarantine folder you can restore from.
                        </p>
                    </div>
                    <Button render={<Link href="/libraries/new" />} className="h-11 w-full sm:w-auto">
                        <Plus aria-hidden="true" data-icon="inline-start" />
                        Add library
                    </Button>
                </header>

                <section aria-labelledby="libraries-heading" className="flex flex-col gap-3">
                    <h2 id="libraries-heading" className="text-xs font-medium text-muted-foreground">
                        Recent libraries
                    </h2>
                    <RecentLibraries libraries={libraries} />
                </section>
            </div>
        </PageShell>
    );
}
