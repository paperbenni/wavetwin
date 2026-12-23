import { Link } from '@inertiajs/react';
import { Disclosure } from '@/components/Disclosure';
import { Panel } from '@/components/Panels';
import { buttonVariants } from '@/components/ui/button';
import { pluralize } from '@/lib/format';
import type { Eligibility } from '@/lib/types';
import { cn } from '@/lib/utils';

export function PlanBand({ libraryId, eligibility }: { libraryId: string; eligibility: Eligibility }) {
    const eligibleGroups = eligibility.eligibleGroups ?? 0;
    const removalCount = eligibility.removalCount ?? 0;
    const skipped = eligibility.skipped ?? [];

    if (eligibleGroups <= 0) {
        return null;
    }

    const title = `${eligibleGroups} ${pluralize(eligibleGroups, 'group')} ${eligibleGroups === 1 ? 'has' : 'have'} a recommended keeper.`;
    const body = `Keep ${eligibleGroups === 1 ? 'that copy' : 'those copies'} and move ${removalCount} extra ${pluralize(removalCount, 'file')} to quarantine. You will review every file before anything moves.`;
    const buttonLabel = `Review removal of ${removalCount} ${pluralize(removalCount, 'file')}`;

    return (
        <div className="space-y-3">
            <Panel className="gap-4 border-primary/25 bg-accent/40 sm:flex-row sm:items-center sm:justify-between">
                <div className="min-w-0 space-y-1">
                    <h2 className="text-[16px] font-semibold">{title}</h2>
                    <p className="text-[14px] leading-[1.5] text-foreground">{body}</p>
                </div>
                <Link
                    href={`/libraries/${libraryId}/removals/recommended`}
                    className={cn(buttonVariants({ size: 'lg' }), 'w-full shrink-0 sm:w-auto')}
                >
                    {buttonLabel}
                </Link>
            </Panel>
            {skipped.length > 0 && (
                <Disclosure
                    title={`${skipped.length} ${pluralize(skipped.length, 'group')} ${skipped.length === 1 ? 'needs' : 'need'} a closer look`}
                >
                    <ul className="divide-y divide-border text-muted-foreground">
                        {skipped.map((item, index) => (
                            <li key={`${item.groupId ?? item.title}-${index}`} className="py-1.5 first:pt-0 last:pb-0">
                                <span className="font-medium text-foreground">{item.title}</span>: {item.reason}
                            </li>
                        ))}
                    </ul>
                </Disclosure>
            )}
        </div>
    );
}
