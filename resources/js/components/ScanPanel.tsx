import { CircleAlert } from 'lucide-react';
import { ScanAgainButton } from '@/components/ScanAgainButton';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card';
import { Progress } from '@/components/ui/progress';
import { Spinner } from '@/components/ui/spinner';
import { isScanActive } from '@/lib/inertia';
import type { ScanState } from '@/lib/types';

export function ScanPanel({ libraryId, scan }: { libraryId: string; scan: ScanState }) {
    const phase = scan.phase ?? 'idle';

    if (phase === 'failed') {
        return (
            <Card role="alert" className="border-quarantine/50 bg-quarantine-soft/50">
                <CardHeader>
                    <CardTitle className="flex items-start gap-2 text-base">
                        <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-quarantine" />
                        <span>The last scan did not finish.</span>
                    </CardTitle>
                    {scan.message && (
                        <CardDescription className="break-words text-foreground">{scan.message}</CardDescription>
                    )}
                </CardHeader>
                <CardContent>
                    <p className="text-sm leading-relaxed text-muted-foreground">
                        Some results may already have changed. Fix the problem above, then scan again.
                    </p>
                </CardContent>
                <CardFooter>
                    <ScanAgainButton libraryId={libraryId} scan={scan} size="default" />
                </CardFooter>
            </Card>
        );
    }

    if (!isScanActive(scan)) {
        return null;
    }

    const isFingerprinting = phase === 'fingerprinting';
    const completed = typeof scan.completed === 'number' ? scan.completed : 0;
    const total = typeof scan.total === 'number' ? scan.total : 0;
    const percent = total > 0 ? Math.min(100, Math.max(0, Math.round((completed / total) * 100))) : 0;
    const stepLabel =
        phase === 'discovering'
            ? 'Looking for audio files'
            : phase === 'fingerprinting'
              ? 'Reading acoustic fingerprints'
              : 'Comparing fingerprints';

    return (
        <Card>
            <CardHeader>
                <CardTitle className="flex items-center gap-2 text-base">
                    <Spinner aria-hidden="true" />
                    <span>{stepLabel}</span>
                </CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
                {isFingerprinting && total > 0 && <Progress value={percent} aria-label={stepLabel} />}
                {isFingerprinting && (
                    <div className="flex flex-col gap-1 text-sm leading-relaxed text-muted-foreground">
                        <p className="tabular-nums">
                            {completed} of {total} files · {percent}%
                        </p>
                        {scan.currentFile && (
                            <p className="truncate" title={scan.currentFile}>
                                Reading: {scan.currentFile}
                            </p>
                        )}
                    </div>
                )}
                <p className="text-sm leading-relaxed text-muted-foreground">
                    Results update here when the scan finishes. You can leave this page and come back.
                </p>
            </CardContent>
        </Card>
    );
}
