import { Link, router } from '@inertiajs/react';
import { ArrowUp, ChevronLeft, ChevronRight, CircleAlert, Folder, Home, Plus } from 'lucide-react';
import { useRef, useState, type FormEvent } from 'react';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from '@/components/ui/card';
import { Empty, EmptyDescription } from '@/components/ui/empty';
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field';
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group';
import { Spinner } from '@/components/ui/spinner';
import type { BrowseState } from '@/lib/types';

interface FolderPickerProps {
    browse: BrowseState;
    pathError?: string | null;
}

export function FolderPicker({ browse, pathError }: FolderPickerProps) {
    const directories = browse.directories ?? [];
    const [pathInput, setPathInput] = useState(browse.path ?? '');
    const [browsePending, setBrowsePending] = useState(false);
    const [addPending, setAddPending] = useState(false);
    const browseInFlight = useRef(false);
    const addInFlight = useRef(false);
    const [localError, setLocalError] = useState<string | null>(null);

    const browseTo = (target: string) => {
        if (browseInFlight.current) {
            return;
        }

        browseInFlight.current = true;
        setBrowsePending(true);
        setLocalError(null);
        setPathInput(target);
        router.get(
            '/libraries/new',
            { browse: target },
            {
                only: ['browse'],
                preserveScroll: true,
                preserveState: true,
                onFinish: () => {
                    browseInFlight.current = false;
                    setBrowsePending(false);
                },
            },
        );
    };

    const goToTarget = (target: string | null | undefined) => {
        if (target) {
            browseTo(target);
        }
    };

    const submitBrowse = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!pathInput.trim()) {
            setLocalError('Enter a folder path to browse.');
            return;
        }
        browseTo(pathInput);
    };

    const submitAdd = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!pathInput.trim()) {
            setLocalError('Enter a folder path to add as a library.');
            return;
        }
        if (addInFlight.current) {
            return;
        }

        addInFlight.current = true;
        setAddPending(true);
        router.post(
            '/libraries',
            { path: pathInput },
            {
                preserveScroll: true,
                onFinish: () => {
                    addInFlight.current = false;
                    setAddPending(false);
                },
            },
        );
    };

    const fieldError = localError ?? pathError ?? null;
    const browseError = browse.error ?? null;
    const hasBrowseError = Boolean(browseError);
    const showUp = Boolean(browse.parent);
    const showHome = Boolean(browse.home && browse.path !== browse.home);

    return (
        <Card>
            <CardHeader>
                <CardTitle>Choose a folder</CardTitle>
                <CardDescription>
                    Pick a folder on this computer. Hidden folders and symbolic links are skipped.
                </CardDescription>
            </CardHeader>

            <CardContent className="flex flex-col gap-4">
                <form onSubmit={submitBrowse} noValidate>
                    <FieldGroup>
                        <Field data-invalid={Boolean(fieldError)}>
                            <FieldLabel htmlFor="folder-path">Folder path</FieldLabel>
                            <InputGroup className="h-11">
                                <InputGroupAddon>
                                    <Folder aria-hidden="true" />
                                </InputGroupAddon>
                                <InputGroupInput
                                    id="folder-path"
                                    name="path"
                                    value={pathInput}
                                    onChange={(event) => {
                                        setPathInput(event.target.value);
                                        if (localError) {
                                            setLocalError(null);
                                        }
                                    }}
                                    className="font-mono"
                                    autoComplete="off"
                                    autoCapitalize="none"
                                    autoCorrect="off"
                                    spellCheck={false}
                                    aria-invalid={Boolean(fieldError)}
                                    aria-describedby={
                                        fieldError ? 'folder-path-error' : hasBrowseError ? 'browse-error' : undefined
                                    }
                                />
                            </InputGroup>
                            {fieldError && <FieldError id="folder-path-error">{fieldError}</FieldError>}
                        </Field>
                    </FieldGroup>
                </form>

                {(showUp || showHome) && (
                    <div className="flex flex-wrap items-center gap-2">
                        {showUp && (
                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                aria-label="Go to parent folder"
                                disabled={browsePending}
                                onClick={() => goToTarget(browse.parent)}
                                className="h-11"
                            >
                                {browsePending ? (
                                    <Spinner aria-hidden="true" data-icon="inline-start" />
                                ) : (
                                    <ArrowUp aria-hidden="true" data-icon="inline-start" />
                                )}
                                Up
                            </Button>
                        )}
                        {showHome && (
                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                aria-label="Go to home folder"
                                disabled={browsePending}
                                onClick={() => goToTarget(browse.home)}
                                className="h-11"
                            >
                                <Home aria-hidden="true" data-icon="inline-start" />
                                Home
                            </Button>
                        )}
                    </div>
                )}

                <div className="flex flex-col gap-2">
                    <div className="text-sm font-medium">Subfolders ({directories.length})</div>
                    {hasBrowseError && (
                        <Alert id="browse-error" variant="destructive">
                            <CircleAlert aria-hidden="true" />
                            <AlertDescription>{browseError}</AlertDescription>
                        </Alert>
                    )}
                    <div className="max-h-64 overflow-y-auto rounded-lg border">
                        {directories.length === 0 ? (
                            <Empty className="p-4">
                                <EmptyDescription>
                                    No subfolders here. You can still add this folder as a library.
                                </EmptyDescription>
                            </Empty>
                        ) : (
                            <ul className="divide-y">
                                {directories.map((directory) => (
                                    <li key={directory.path}>
                                        <Button
                                            type="button"
                                            variant="ghost"
                                            disabled={browsePending}
                                            onClick={() => browseTo(directory.path)}
                                            className="h-11 w-full justify-start gap-2 rounded-none px-3"
                                        >
                                            <Folder aria-hidden="true" data-icon="inline-start" />
                                            <span className="min-w-0 flex-1 truncate text-left">{directory.name}</span>
                                            <ChevronRight aria-hidden="true" data-icon="inline-end" />
                                        </Button>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </div>
                </div>
            </CardContent>

            <CardFooter className="flex flex-col gap-2 sm:flex-row sm:justify-between">
                <Button render={<Link href="/" />} variant="ghost" className="h-11 w-full sm:w-auto">
                    <ChevronLeft aria-hidden="true" data-icon="inline-start" />
                    Cancel
                </Button>
                <form onSubmit={submitAdd} className="w-full sm:w-auto">
                    <Button
                        type="submit"
                        disabled={addPending}
                        aria-busy={addPending || undefined}
                        className="h-11 w-full sm:w-auto"
                    >
                        {addPending ? (
                            <Spinner aria-hidden="true" data-icon="inline-start" />
                        ) : (
                            <Plus aria-hidden="true" data-icon="inline-start" />
                        )}
                        {addPending ? 'Adding library...' : 'Add library'}
                    </Button>
                </form>
            </CardFooter>
        </Card>
    );
}
