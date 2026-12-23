import { Head, router, usePage } from '@inertiajs/react';
import { Eye, EyeOff, Loader2 } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { BrandLockup } from '@/components/Brand';
import { ErrorAlert, Panel } from '@/components/Panels';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import type { LoginProps } from '@/lib/types';

const WRONG_KEY_MESSAGE = 'That key is not correct. Check the terminal output and try again.';

function stripKeyFromNext(raw: string): { next: string; hadKey: boolean } {
    if (!raw.startsWith('/') || raw.startsWith('//') || raw.includes('\\')) {
        return { next: '/', hadKey: false };
    }

    const queryIndex = raw.indexOf('?');
    if (queryIndex === -1) {
        return { next: raw, hadKey: false };
    }

    const pathPart = raw.slice(0, queryIndex) || '/';
    const [query, hash = ''] = raw.slice(queryIndex + 1).split('#');
    const params = new URLSearchParams(query);
    if (!params.has('key')) {
        return { next: raw, hadKey: false };
    }

    params.delete('key');
    const remaining = params.toString();
    return {
        next: `${pathPart}${remaining ? `?${remaining}` : ''}${hash ? `#${hash}` : ''}`,
        hadKey: true,
    };
}

function loginErrorText(error: LoginProps['error']): { expired: boolean; message: string } | null {
    if (!error) {
        return null;
    }

    const wrongMessage = WRONG_KEY_MESSAGE;
    const expiredMessage = 'Your session has ended. Enter the access key to continue.';

    if (typeof error === 'string') {
        const value = error.trim();
        if (!value) {
            return null;
        }
        if (value === 'session_expired' || value === 'expired' || value === 'session_ended') {
            return { expired: true, message: expiredMessage };
        }
        if (value === 'invalid_key' || value === 'invalid') {
            return { expired: false, message: wrongMessage };
        }
        return { expired: false, message: value.includes(' ') ? value : wrongMessage };
    }

    if (typeof error === 'object') {
        const code = typeof error.code === 'string' ? error.code : '';
        if (code === 'session_expired' || code === 'expired' || code === 'session_ended') {
            return { expired: true, message: expiredMessage };
        }
        if (code === 'invalid_key' || code === 'invalid') {
            return { expired: false, message: wrongMessage };
        }
        if (typeof error.message === 'string' && error.message.trim()) {
            return { expired: false, message: error.message };
        }
        if (error.code) {
            return { expired: false, message: wrongMessage };
        }
    }

    return { expired: false, message: wrongMessage };
}

export default function Login() {
    const page = usePage<LoginProps>();
    const props = page.props;
    const rawNext = typeof props.next === 'string' && props.next ? props.next : '/';
    const { next, hadKey } = stripKeyFromNext(rawNext);
    const errorInfo =
        loginErrorText(props.error ?? null) ?? (hadKey ? { expired: false, message: WRONG_KEY_MESSAGE } : null);

    const [keyValue, setKeyValue] = useState('');
    const [showKey, setShowKey] = useState(false);
    const [pending, setPending] = useState(false);
    const inFlight = useRef(false);

    useEffect(() => {
        if (typeof window === 'undefined') {
            return;
        }
        if (window.matchMedia('(min-width: 1024px)').matches) {
            document.getElementById('access-key')?.focus({ preventScroll: true });
        }
    }, []);

    const submit = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (inFlight.current) {
            return;
        }

        inFlight.current = true;
        setPending(true);
        router.post(
            '/login',
            { key: keyValue, next },
            {
                preserveScroll: true,
                onFinish: () => {
                    inFlight.current = false;
                    setPending(false);
                },
            },
        );
    };

    return (
        <>
            <Head title="Wave Twin" />
            <main id="main" className="flex min-h-dvh flex-col items-center justify-center bg-background px-4 py-10">
                <div className="mb-5">
                    <BrandLockup />
                </div>
                <Panel className="w-full max-w-sm gap-4 p-5 sm:p-6">
                    <div className="space-y-1.5">
                        <h1 className="page-title">Enter your access key</h1>
                        <p className="text-[14px] leading-[1.5] text-muted-foreground">
                            Use the key printed in the terminal where Wave Twin is running.
                        </p>
                    </div>

                    {errorInfo && (
                        <ErrorAlert className="rounded-lg" role="alert">
                            {errorInfo.message}
                        </ErrorAlert>
                    )}

                    <form onSubmit={submit} className="space-y-4" noValidate>
                        <div className="space-y-1.5">
                            <Label htmlFor="access-key" className="text-[13px]">
                                Access key
                            </Label>
                            <div className="relative">
                                <Input
                                    id="access-key"
                                    name="key"
                                    type={showKey ? 'text' : 'password'}
                                    value={keyValue}
                                    onChange={(event) => setKeyValue(event.target.value)}
                                    autoComplete="off"
                                    autoCapitalize="none"
                                    autoCorrect="off"
                                    spellCheck={false}
                                    readOnly={pending}
                                    className="pr-12 text-base"
                                    aria-invalid={Boolean(errorInfo)}
                                />
                                <button
                                    type="button"
                                    onClick={() => setShowKey((current) => !current)}
                                    aria-label={showKey ? 'Hide access key' : 'Show access key'}
                                    title={showKey ? 'Hide access key' : 'Show access key'}
                                    aria-pressed={showKey}
                                    disabled={pending}
                                    className="absolute top-0 right-0 inline-flex size-11 items-center justify-center rounded-lg text-muted-foreground transition-fast hover:bg-accent hover:text-foreground disabled:opacity-50"
                                >
                                    {showKey ? (
                                        <EyeOff aria-hidden="true" className="size-[18px]" />
                                    ) : (
                                        <Eye aria-hidden="true" className="size-[18px]" />
                                    )}
                                </button>
                            </div>
                        </div>

                        <Button
                            type="submit"
                            size="lg"
                            disabled={pending}
                            aria-busy={pending || undefined}
                            className="h-12 w-full"
                        >
                            {pending && <Loader2 aria-hidden="true" className="size-4 animate-spin" />}
                            {pending ? 'Unlocking...' : 'Unlock'}
                        </Button>
                    </form>
                </Panel>
            </main>
        </>
    );
}
