import { router } from '@inertiajs/react';
import { Link } from '@inertiajs/react';
import { MessagePanel } from '@/components/Panels';
import { Button, buttonVariants } from '@/components/ui/button';
import { cn } from '@/lib/utils';

export function LibraryOpenError({ message }: { message: string }) {
    return (
        <MessagePanel
            title="This library could not be opened."
            body={
                <div className="space-y-1">
                    <p className="[overflow-wrap:anywhere]">{message}</p>
                    <p>Check that the folder still exists and can be read, then try again.</p>
                </div>
            }
            actions={
                <>
                    <Button type="button" onClick={() => router.reload()}>
                        Try again
                    </Button>
                    <Link href="/" className={cn(buttonVariants({ variant: 'ghost' }))}>
                        Go to Home
                    </Link>
                </>
            }
        />
    );
}
