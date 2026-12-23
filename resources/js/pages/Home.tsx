import { usePage } from '@inertiajs/react';
import { FolderPicker } from '@/components/home/FolderPicker';
import { RecentLibraries } from '@/components/home/RecentLibraries';
import { HomeBar } from '@/components/shell/HomeBar';
import { PageShell } from '@/components/shell/PageShell';
import { firstError } from '@/lib/inertia';
import type { BrowseState, HomeProps } from '@/lib/types';
import { cn } from '@/lib/utils';

const DEFAULT_BROWSE: BrowseState = {
    path: '',
    displayPath: '',
    parent: null,
    home: '',
    directories: [],
    error: null,
};

function TickWave() {
    const heights = [1, 2, 4, 6, 3, 5, 7, 4, 2, 3, 6, 4, 2, 1, 3, 5, 4, 2, 1, 2];

    return (
        <svg
            aria-hidden="true"
            focusable="false"
            viewBox="0 0 48 12"
            width="48"
            height="12"
            fill="currentColor"
            className="text-primary/20"
        >
            {heights.map((height, index) => (
                <rect key={index} x={index * 2.4} y={(12 - height) / 2} width="1" height={height} rx="0.5" />
            ))}
        </svg>
    );
}

export default function Home() {
    const page = usePage<HomeProps>();
    const props = page.props;
    const libraries = props.libraries ?? [];
    const browse = props.browse ?? DEFAULT_BROWSE;
    const authEnabled = Boolean(props.auth?.enabled);
    const pathError = firstError(props.errors ?? {}, 'path');
    const hasLibraries = libraries.length > 0;

    return (
        <PageShell maxWidth="home" header={<HomeBar authEnabled={authEnabled} maxWidth="home" />}>
            <div className="space-y-6 sm:space-y-8">
                <header className="max-w-2xl">
                    <h1 tabIndex={-1} className="page-title focus-target">
                        Find duplicate music by sound.
                    </h1>
                    <p className="mt-3 text-[15px] leading-[1.55] text-muted-foreground">
                        Scan a folder on this computer, listen to copies side by side, and move the extras to a
                        quarantine folder you can restore from.
                    </p>
                    <div className="mt-4">
                        <TickWave />
                    </div>
                </header>

                <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_400px] lg:items-start lg:gap-8">
                    <section
                        aria-labelledby="recent-libraries-heading"
                        className={cn('min-w-0 space-y-3', hasLibraries ? 'order-1 lg:order-1' : 'order-2 lg:order-1')}
                    >
                        <h2 id="recent-libraries-heading" className="text-[13px] font-medium text-muted-foreground">
                            Recent libraries
                        </h2>
                        <RecentLibraries libraries={libraries} />
                    </section>

                    <div className={cn('min-w-0', hasLibraries ? 'order-2 lg:order-2' : 'order-1 lg:order-2')}>
                        <FolderPicker browse={browse} pathError={pathError} />
                    </div>
                </div>
            </div>
        </PageShell>
    );
}
