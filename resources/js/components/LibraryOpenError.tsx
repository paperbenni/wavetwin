import { router, Link } from '@inertiajs/react';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardFooter, CardHeader } from '@/components/ui/card';
import { pageTitleClass } from '@/lib/utils';

export function LibraryOpenError({ message }: { message: string }) {
    return (
        <Card className="mx-auto max-w-2xl">
            <CardHeader>
                <h1 tabIndex={-1} className={pageTitleClass}>
                    This library could not be opened.
                </h1>
            </CardHeader>
            <CardContent className="flex flex-col gap-2 text-sm leading-relaxed text-muted-foreground">
                <p className="break-words text-foreground">{message}</p>
                <p>Check that the folder still exists and can be read, then try again.</p>
            </CardContent>
            <CardFooter className="flex flex-col gap-2 sm:flex-row">
                <Button type="button" onClick={() => router.reload()} className="h-11 w-full sm:w-auto">
                    Try again
                </Button>
                <Button render={<Link href="/" />} variant="ghost" className="h-11 w-full sm:w-auto">
                    Go to Home
                </Button>
            </CardFooter>
        </Card>
    );
}
