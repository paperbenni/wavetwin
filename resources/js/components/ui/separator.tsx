import * as SeparatorPrimitive from '@ui-sdk/react/separator';
import * as React from 'react';

import { cn } from '@/lib/utils';

function Separator({
    className,
    orientation = 'horizontal',
    decorative = true,
    ...props
}: Omit<React.ComponentProps<typeof SeparatorPrimitive.Separator>, 'className'> & {
    className?: string;
}) {
    return (
        <SeparatorPrimitive.Separator
            decorative={decorative}
            orientation={orientation}
            className={cn(
                'bg-border shrink-0 data-[orientation=horizontal]:h-px data-[orientation=horizontal]:w-full data-[orientation=vertical]:h-full data-[orientation=vertical]:w-px',
                className,
            )}
            {...props}
        />
    );
}

export { Separator };
