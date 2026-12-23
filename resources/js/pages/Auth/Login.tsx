import { Head, router, usePage } from '@inertiajs/react';
import { CircleAlert, Eye, EyeOff, KeyRound } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { BrandLockup } from '@/components/Brand';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardFooter, CardHeader } from '@/components/ui/card';
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field';
import { InputGroup, InputGroupAddon, InputGroupInput } from '@/components/ui/input-group';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import type { LoginProps } from '@/lib/types';
import { pageTitleClass } from '@/lib/utils';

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
                <Card className="w-full max-w-sm">
                    <CardHeader>
                        <h1 tabIndex={-1} className={`${pageTitleClass} text-2xl sm:text-3xl`}>
                            Enter your access key
                        </h1>
                        <CardDescription className="leading-relaxed">
                            Use the key printed in the terminal where Wave Twin is running.
                        </CardDescription>
                    </CardHeader>
                    <CardContent className="flex flex-col gap-4">
                        {errorInfo && (
                            <Alert variant="destructive" role="alert">
                                <CircleAlert aria-hidden="true" />
                                <AlertDescription>{errorInfo.message}</AlertDescription>
                            </Alert>
                        )}

                        <form id="login-form" onSubmit={submit} noValidate>
                            <FieldGroup>
                                <Field data-invalid={Boolean(errorInfo)}>
                                    <FieldLabel htmlFor="access-key">Access key</FieldLabel>
                                    <InputGroup className="h-11">
                                        <InputGroupAddon>
                                            <KeyRound aria-hidden="true" />
                                        </InputGroupAddon>
                                        <InputGroupInput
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
                                            aria-invalid={Boolean(errorInfo)}
                                        />
                                        <InputGroupAddon align="inline-end" className="pr-1">
                                            <Tooltip>
                                                <TooltipTrigger
                                                    render={
                                                        <Button
                                                            type="button"
                                                            variant="ghost"
                                                            size="icon"
                                                            onClick={() => setShowKey((current) => !current)}
                                                            aria-label={showKey ? 'Hide access key' : 'Show access key'}
                                                            aria-pressed={showKey}
                                                            disabled={pending}
                                                            className="size-11"
                                                        />
                                                    }
                                                >
                                                    {showKey ? (
                                                        <EyeOff aria-hidden="true" />
                                                    ) : (
                                                        <Eye aria-hidden="true" />
                                                    )}
                                                </TooltipTrigger>
                                                <TooltipContent>
                                                    {showKey ? 'Hide access key' : 'Show access key'}
                                                </TooltipContent>
                                            </Tooltip>
                                        </InputGroupAddon>
                                    </InputGroup>
                                </Field>
                            </FieldGroup>
                        </form>
                    </CardContent>
                    <CardFooter>
                        <Button
                            type="submit"
                            form="login-form"
                            size="lg"
                            disabled={pending}
                            aria-busy={pending || undefined}
                            className="h-11 w-full"
                        >
                            {pending && <Spinner aria-hidden="true" data-icon="inline-start" />}
                            {pending ? 'Unlocking...' : 'Unlock'}
                        </Button>
                    </CardFooter>
                </Card>
            </main>
        </>
    );
}
