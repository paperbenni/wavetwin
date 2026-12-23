import { router } from '@inertiajs/react';
import { RefreshCw } from 'lucide-react';
import { useRef, useState } from 'react';
import { Button } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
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

    if (iconOnlyOnMobile) {
        return (
            <>
                <Tooltip>
                    <TooltipTrigger
                        render={
                            <Button
                                type="button"
                                variant="outline"
                                size="icon"
                                disabled={scanning}
                                aria-label={label}
                                aria-busy={pending || undefined}
                                onClick={startScan}
                                className={cn('size-11 shrink-0 sm:hidden', className)}
                            />
                        }
                    >
                        {scanning ? <Spinner aria-hidden="true" /> : <RefreshCw aria-hidden="true" />}
                    </TooltipTrigger>
                    <TooltipContent>{label}</TooltipContent>
                </Tooltip>
                <Button
                    type="button"
                    variant="outline"
                    size={size}
                    disabled={scanning}
                    aria-busy={pending || undefined}
                    onClick={startScan}
                    className={cn('hidden h-11 shrink-0 sm:inline-flex', fullWidth && 'w-full', className)}
                >
                    {scanning ? (
                        <Spinner aria-hidden="true" data-icon="inline-start" />
                    ) : (
                        <RefreshCw aria-hidden="true" data-icon="inline-start" />
                    )}
                    {label}
                </Button>
            </>
        );
    }

    return (
        <Button
            type="button"
            variant="outline"
            size={size}
            disabled={scanning}
            aria-busy={pending || undefined}
            onClick={startScan}
            className={cn('h-11', fullWidth && 'w-full', className)}
        >
            {scanning ? (
                <Spinner aria-hidden="true" data-icon="inline-start" />
            ) : (
                <RefreshCw aria-hidden="true" data-icon="inline-start" />
            )}
            {label}
        </Button>
    );
}
