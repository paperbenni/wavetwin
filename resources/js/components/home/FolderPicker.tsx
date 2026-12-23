import { router } from '@inertiajs/react';
import { ArrowUp, ChevronRight, Folder, Home, Loader2 } from 'lucide-react';
import { useRef, useState, type FormEvent } from 'react';
import { ErrorAlert, Panel } from '@/components/Panels';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import type { BrowseState } from '@/lib/types';

interface FolderPickerProps {
    browse: BrowseState;
    pathError?: string | null;
}

export function FolderPicker({ browse, pathError }: FolderPickerProps) {
    const directories = browse.directories ?? [];
    const [pathInput, setPathInput] = useState(browse.path ?? '');
    const [browsePending, setBrowsePending] = useState(false);
    const [scanPending, setScanPending] = useState(false);
    const browseInFlight = useRef(false);
    const scanInFlight = useRef(false);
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
            '/',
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

    const submitScan = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (scanInFlight.current) {
            return;
        }

        scanInFlight.current = true;
        setScanPending(true);
        router.post(
            '/libraries',
            { path: pathInput },
            {
                preserveScroll: true,
                onFinish: () => {
                    scanInFlight.current = false;
                    setScanPending(false);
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
        <Panel className="gap-4">
            <div>
                <h2 className="text-[16px] font-semibold">Scan a folder</h2>
                <p className="mt-1 text-[13px] leading-[1.45] text-muted-foreground">
                    Pick a folder on this computer. Hidden folders and symbolic links are skipped.
                </p>
            </div>

            <form onSubmit={submitBrowse} noValidate>
                <div className="space-y-1.5">
                    <Label htmlFor="folder-path" className="text-[13px]">
                        Folder path
                    </Label>
                    <Input
                        id="folder-path"
                        name="path"
                        value={pathInput}
                        onChange={(event) => {
                            setPathInput(event.target.value);
                            if (localError) {
                                setLocalError(null);
                            }
                        }}
                        className="font-mono text-base sm:text-[14px]"
                        autoComplete="off"
                        autoCapitalize="none"
                        autoCorrect="off"
                        spellCheck={false}
                        aria-invalid={Boolean(fieldError || hasBrowseError)}
                        aria-describedby={
                            fieldError ? 'folder-path-error' : hasBrowseError ? 'browse-error' : undefined
                        }
                    />
                    {fieldError && (
                        <p id="folder-path-error" className="text-[13px] leading-[1.45] text-destructive">
                            {fieldError}
                        </p>
                    )}
                </div>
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
                        >
                            {browsePending ? (
                                <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                            ) : (
                                <ArrowUp aria-hidden="true" className="size-4" />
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
                        >
                            <Home aria-hidden="true" className="size-4" />
                            Home
                        </Button>
                    )}
                </div>
            )}

            <div className="space-y-1.5">
                <div className="text-[13px] font-medium">Subfolders ({directories.length})</div>
                <div className="max-h-64 overflow-y-auto rounded-lg border border-border">
                    {hasBrowseError && directories.length === 0 ? (
                        <div className="p-3">
                            <ErrorAlert id="browse-error" className="rounded-lg">
                                {browseError}
                            </ErrorAlert>
                        </div>
                    ) : directories.length === 0 ? (
                        <p className="p-4 text-[13px] leading-[1.45] text-muted-foreground">
                            No subfolders here. You can still scan this folder.
                        </p>
                    ) : (
                        <ul>
                            {hasBrowseError && (
                                <li className="border-b border-border p-3">
                                    <ErrorAlert id="browse-error" className="rounded-lg">
                                        {browseError}
                                    </ErrorAlert>
                                </li>
                            )}
                            {directories.map((directory) => (
                                <li key={directory.path} className="border-b border-border last:border-b-0">
                                    <button
                                        type="button"
                                        disabled={browsePending}
                                        onClick={() => browseTo(directory.path)}
                                        className="flex min-h-11 w-full items-center gap-2 px-3 text-left text-[14px] transition-fast hover:bg-accent/40 disabled:opacity-50"
                                    >
                                        <Folder aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
                                        <span className="min-w-0 flex-1 truncate">{directory.name}</span>
                                        <ChevronRight
                                            aria-hidden="true"
                                            className="size-4 shrink-0 text-muted-foreground"
                                        />
                                    </button>
                                </li>
                            ))}
                        </ul>
                    )}
                </div>
            </div>

            <form onSubmit={submitScan}>
                <Button
                    type="submit"
                    size="lg"
                    disabled={scanPending}
                    aria-busy={scanPending || undefined}
                    className="h-12 w-full"
                >
                    {scanPending && <Loader2 aria-hidden="true" className="size-4 animate-spin" />}
                    {scanPending ? 'Opening folder...' : 'Scan this folder'}
                </Button>
            </form>
        </Panel>
    );
}
