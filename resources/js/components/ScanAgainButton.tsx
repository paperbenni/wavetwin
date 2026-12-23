import { router } from '@inertiajs/react';
import { Loader2, RefreshCw } from 'lucide-react';
import { useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { isScanActive } from '@/lib/inertia';
import type { ScanState } from '@/lib/types';
import { cn } from '@/lib/utils';

interface ScanAgainButtonProps {
    libraryId: string;
    scan?: ScanState | null;
    className?: string;
    size?: 'sm' | 'default';
    iconOnlyOnMobile?: boolean;
    fullWidth?: boolean;
    onDone?: () => void;
}

export function ScanAgainButton({
    libraryId,
    scan,
    className,
    size = 'sm',
    iconOnlyOnMobile = false,
    fullWidth = false,
    onDone,
}: ScanAgainButtonProps) {
    const [pending, setPending] = useState(false);
    const inFlight = useRef(false);
    const scanning = isScanActive(scan) || pending;
    const label = scanning ? 'Scanning...' : 'Scan again';

    const startScan = () => {
        if (scanning || inFlight.current) {
            return;
        }

        inFlight.current = true;
        setPending(true);
        router.post(
            `/libraries/${libraryId}/scan`,
            {},
            {
                preserveScroll: true,
                onSuccess: () => {
                    onDone?.();
                },
                onFinish: () => {
                    inFlight.current = false;
                    setPending(false);
                },
            },
        );
    };

    return (
        <Button
            type="button"
            variant="outline"
            size={size}
            disabled={scanning}
            aria-label={iconOnlyOnMobile ? label : undefined}
            title={iconOnlyOnMobile ? label : undefined}
            aria-busy={pending || undefined}
            onClick={startScan}
            className={cn(iconOnlyOnMobile && 'w-11 px-0 sm:w-auto sm:px-3', fullWidth && 'w-full', className)}
        >
            {scanning ? (
                <Loader2 aria-hidden="true" className="size-4 animate-spin" />
            ) : (
                <RefreshCw aria-hidden="true" className="size-4" />
            )}
            <span className={cn(iconOnlyOnMobile && 'hidden sm:inline')}>{label}</span>
        </Button>
    );
}
