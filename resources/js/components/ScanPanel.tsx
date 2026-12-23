import { CircleAlert, Loader2 } from 'lucide-react';
import { Panel } from '@/components/Panels';
import { ScanAgainButton } from '@/components/ScanAgainButton';
import { Progress } from '@/components/ui/progress';
import { isScanActive } from '@/lib/inertia';
import type { ScanState } from '@/lib/types';

export function ScanPanel({ libraryId, scan }: { libraryId: string; scan: ScanState }) {
    const phase = scan.phase ?? 'idle';

    if (phase === 'failed') {
        return (
            <Panel role="alert" className="gap-3 border-quarantine/50 bg-quarantine-soft/50">
                <div className="flex items-start gap-3">
                    <CircleAlert aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-quarantine" />
                    <div className="min-w-0 space-y-1">
                        <h2 className="text-[15px] font-semibold">The last scan did not finish.</h2>
                        {scan.message && (
                            <p className="text-[13px] leading-[1.45] text-foreground [overflow-wrap:anywhere]">
                                {scan.message}
                            </p>
                        )}
                        <p className="text-[13px] leading-[1.45] text-muted-foreground">
                            Some results may already have changed. Fix the problem above, then scan again.
                        </p>
                    </div>
                </div>
                <div>
                    <ScanAgainButton libraryId={libraryId} scan={scan} size="default" />
                </div>
            </Panel>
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
        <Panel className="gap-3">
            <div className="flex items-center gap-2">
                <Loader2 aria-hidden="true" className="size-4 shrink-0 animate-spin text-primary" />
                <h2 className="text-[15px] font-semibold">{stepLabel}</h2>
            </div>
            <Progress value={isFingerprinting ? percent : null} aria-label={stepLabel} className="h-2" />
            {isFingerprinting && (
                <div className="space-y-0.5 text-[13px] leading-[1.45] text-muted-foreground">
                    <p className="tnum">
                        {completed} of {total} files · {percent}%
                    </p>
                    {scan.currentFile && (
                        <p className="truncate" title={scan.currentFile}>
                            Reading: {scan.currentFile}
                        </p>
                    )}
                </div>
            )}
            <p className="text-[13px] leading-[1.45] text-muted-foreground">
                Results update here when the scan finishes. You can leave this page and come back.
            </p>
        </Panel>
    );
}
