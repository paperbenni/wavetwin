import { Link } from '@inertiajs/react';
import { Disclosure } from '@/components/Disclosure';
import { Button } from '@/components/ui/button';
import { Card, CardContent } from '@/components/ui/card';
import { pluralize } from '@/lib/format';
import type { Eligibility } from '@/lib/types';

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
        <div className="flex flex-col gap-3">
            <Card className="border-primary/25 bg-accent/40">
                <CardContent className="flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between">
                    <div className="flex min-w-0 flex-col gap-1">
                        <h2 className="text-base font-semibold">{title}</h2>
                        <p className="text-sm leading-relaxed text-foreground">{body}</p>
                    </div>
                    <Button
                        render={<Link href={`/libraries/${libraryId}/removals/recommended`} />}
                        size="lg"
                        className="h-11 w-full shrink-0 sm:w-auto"
                    >
                        {buttonLabel}
                    </Button>
                </CardContent>
            </Card>
            {skipped.length > 0 && (
                <Disclosure
                    title={`${skipped.length} ${pluralize(skipped.length, 'group')} ${skipped.length === 1 ? 'needs' : 'need'} a closer look`}
                >
                    <ul className="flex flex-col gap-2 text-muted-foreground">
                        {skipped.map((item, index) => (
                            <li key={`${item.groupId ?? item.title}-${index}`}>
                                <span className="font-medium text-foreground">{item.title}</span>: {item.reason}
                            </li>
                        ))}
                    </ul>
                </Disclosure>
            )}
        </div>
    );
}
