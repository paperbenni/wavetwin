import '@fontsource-variable/instrument-sans';
import '@fontsource/instrument-serif/400.css';
import '../css/app.css';
import { createInertiaApp } from '@inertiajs/react';
import { AppErrorBoundary } from '@/components/AppErrorBoundary';
import { Toaster } from '@/components/ui/sonner';

void createInertiaApp({
    serverHead: true,
    progress: {
        color: '#12524f',
    },
    withApp: (app) => (
        <>
            <AppErrorBoundary>{app}</AppErrorBoundary>
            <Toaster />
        </>
    ),
});
