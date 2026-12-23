import '@fontsource-variable/instrument-sans';
import '@fontsource/instrument-serif/400.css';
import '../css/app.css';
import { createInertiaApp } from '@inertiajs/react';
import type { ReactNode } from 'react';
import { AppErrorBoundary } from '@/components/AppErrorBoundary';
import { Toaster } from '@/components/ui/toast';
import { useFlashToast } from '@/hooks/use-flash-toast';

function AppRoot({ app }: { app: ReactNode }) {
    useFlashToast();

    return (
        <>
            <AppErrorBoundary>{app}</AppErrorBoundary>
            <Toaster />
        </>
    );
}

void createInertiaApp({
    serverHead: true,
    progress: {
        color: 'var(--primary)',
    },
    withApp: (app) => <AppRoot app={app} />,
});
