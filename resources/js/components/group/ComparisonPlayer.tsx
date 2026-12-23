import { CircleAlert, Pause, Play, Volume2, VolumeX } from 'lucide-react';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Field, FieldLabel } from '@/components/ui/field';
import { Slider } from '@/components/ui/slider';
import { Spinner } from '@/components/ui/spinner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import type { ComparisonAudioController } from '@/hooks/use-comparison-audio';
import { formatDuration } from '@/lib/format';
interface ComparisonPlayerProps {
    audio: ComparisonAudioController;
}

export function ComparisonPlayer({ audio }: ComparisonPlayerProps) {
    const {
        audioRef,
        audioHandlers,
        activeCopy,
        activeIndex,
        playing,
        buffering,
        time,
        displayDuration,
        muted,
        errored,
        supported,
        togglePlay,
        seekTo,
        toggleMute,
    } = audio;
    const rangeMax = displayDuration > 0 ? displayDuration : 1;
    const rangeValue = Math.min(Math.max(time, 0), rangeMax);
    const activeLabel = activeCopy ? `copy ${activeIndex + 1}` : 'this copy';

    return (
        <Card
            size="sm"
            className="sticky bottom-0 z-10 order-last -mx-4 rounded-none sm:-mx-6 lg:static lg:z-auto lg:order-none lg:mx-0 lg:rounded-xl"
        >
            <CardHeader>
                <CardTitle>Listen and compare</CardTitle>
                <CardDescription className="hidden sm:block">
                    Use the file name buttons in the table to switch copies. Playback keeps the same position so you can
                    hear encoding differences.
                </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
                <p className="min-w-0 text-sm text-muted-foreground">
                    {activeCopy ? (
                        <>
                            Active copy:{' '}
                            <span className="font-medium break-words text-foreground">
                                Copy {activeIndex + 1}, {activeCopy.filename}
                            </span>
                        </>
                    ) : (
                        'No copy to play'
                    )}
                </p>

                <div className="flex flex-wrap items-center gap-x-3 gap-y-3">
                    <Tooltip>
                        <TooltipTrigger
                            render={
                                <Button
                                    type="button"
                                    size="icon"
                                    onClick={togglePlay}
                                    disabled={errored || !activeCopy}
                                    aria-label={playing ? 'Pause' : 'Play'}
                                    className="size-11 shrink-0 rounded-full"
                                />
                            }
                        >
                            {buffering ? (
                                <Spinner aria-hidden="true" />
                            ) : playing ? (
                                <Pause aria-hidden="true" />
                            ) : (
                                <Play aria-hidden="true" />
                            )}
                        </TooltipTrigger>
                        <TooltipContent>{playing ? 'Pause' : 'Play'}</TooltipContent>
                    </Tooltip>

                    <span className="order-2 shrink-0 text-xs text-muted-foreground tabular-nums sm:text-sm">
                        {formatDuration(time)} / {formatDuration(displayDuration)}
                    </span>

                    <Field className="order-4 min-w-0 basis-full gap-0 sm:order-3 sm:flex-1 sm:basis-auto">
                        <FieldLabel className="sr-only">Seek {activeCopy?.filename ?? 'audio'}</FieldLabel>
                        <div className="flex min-h-11 items-center">
                            <Slider
                                value={[rangeValue]}
                                min={0}
                                max={rangeMax}
                                step={1}
                                onValueChange={(next) => {
                                    const value = Array.isArray(next) ? next[0] : next;
                                    if (typeof value === 'number') {
                                        seekTo(value);
                                    }
                                }}
                                disabled={displayDuration <= 0 || errored}
                                aria-label={`Seek ${activeCopy?.filename ?? 'audio'}`}
                                className="min-w-0 flex-1"
                            />
                        </div>
                    </Field>

                    <Tooltip>
                        <TooltipTrigger
                            render={
                                <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon"
                                    onClick={toggleMute}
                                    aria-label={muted ? 'Unmute' : 'Mute'}
                                    aria-pressed={muted}
                                    className="order-3 ml-auto size-11 shrink-0 sm:order-4 sm:ml-0"
                                />
                            }
                        >
                            {muted ? <VolumeX aria-hidden="true" /> : <Volume2 aria-hidden="true" />}
                        </TooltipTrigger>
                        <TooltipContent>{muted ? 'Unmute' : 'Mute'}</TooltipContent>
                    </Tooltip>
                </div>

                {errored ? (
                    <Alert variant="destructive">
                        <CircleAlert aria-hidden="true" />
                        <AlertDescription>This file can't be played in this browser.</AlertDescription>
                    </Alert>
                ) : supported === false ? (
                    <Alert>
                        <CircleAlert aria-hidden="true" />
                        <AlertDescription>
                            {activeCopy?.format
                                ? `Your browser may not play ${activeCopy.format} files. Another copy may play.`
                                : 'Your browser may not play this file. Another copy may play.'}
                        </AlertDescription>
                    </Alert>
                ) : null}

                <audio ref={audioRef} preload="metadata" className="sr-only" {...audioHandlers} />
                <span className="sr-only" aria-live="polite">
                    {activeCopy ? `Selected ${activeLabel}` : ''}
                </span>
            </CardContent>
        </Card>
    );
}
