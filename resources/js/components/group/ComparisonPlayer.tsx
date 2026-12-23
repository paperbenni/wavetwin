import { CircleAlert, Pause, Play, Volume2, VolumeX, Check } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Slider } from '@/components/ui/slider';
import { Spinner } from '@/components/ui/spinner';
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { formatDuration } from '@/lib/format';
import type { GroupCopy } from '@/lib/types';

interface ComparisonPlayerProps {
    copies: GroupCopy[];
    activeId: number;
    onActiveChange: (trackId: number) => void;
}

function fallbackDuration(copy: GroupCopy | undefined): number {
    return copy && Number.isFinite(copy.durationSec) && copy.durationSec > 0 ? copy.durationSec : 0;
}

export function ComparisonPlayer({ copies, activeId, onActiveChange }: ComparisonPlayerProps) {
    const activeCopy = copies.find((copy) => copy.trackId === activeId) ?? copies[0];
    const activeTrackId = activeCopy?.trackId ?? 0;
    const activeUrl = activeCopy?.audioUrl ?? '';
    const activeMime = activeCopy?.mime ?? '';
    const activeDurationSec = fallbackDuration(activeCopy);

    const audioRef = useRef<HTMLAudioElement>(null);
    const activeCopyRef = useRef(activeCopy);
    activeCopyRef.current = activeCopy;

    const [playing, setPlaying] = useState(false);
    const [time, setTime] = useState(0);
    const [duration, setDuration] = useState(activeDurationSec);
    const [muted, setMuted] = useState(false);
    const [errored, setErrored] = useState(false);
    const [supported, setSupported] = useState(true);
    const [buffering, setBuffering] = useState(false);

    const playingRef = useRef(false);
    const switchingRef = useRef(false);
    const loadedUrlRef = useRef<string | null>(null);
    const pendingRef = useRef({ position: 0, resume: false });
    const bufferingTimer = useRef<number | null>(null);

    const clearBufferingTimer = useCallback(() => {
        if (bufferingTimer.current !== null) {
            window.clearTimeout(bufferingTimer.current);
            bufferingTimer.current = null;
        }
    }, []);

    const endBuffering = useCallback(() => {
        clearBufferingTimer();
        setBuffering(false);
    }, [clearBufferingTimer]);

    const beginBuffering = useCallback(() => {
        if (bufferingTimer.current !== null) {
            return;
        }

        bufferingTimer.current = window.setTimeout(() => {
            bufferingTimer.current = null;
            setBuffering(true);
        }, 300);
    }, []);

    useEffect(() => {
        return () => {
            clearBufferingTimer();
            audioRef.current?.pause();
        };
    }, [clearBufferingTimer]);

    useEffect(() => {
        const audio = audioRef.current;
        if (audio) {
            audio.muted = muted;
        }
    }, [muted]);

    useEffect(() => {
        const audio = audioRef.current;
        if (!audio || !activeUrl) {
            return;
        }

        if (loadedUrlRef.current === activeUrl) {
            return;
        }

        const isSwitch = loadedUrlRef.current !== null;
        const ready = audio.readyState > 0;
        const previousPosition = ready ? audio.currentTime : pendingRef.current.position;
        const wasPlaying = isSwitch && (playingRef.current || !audio.paused);
        const nextFallback = activeDurationSec;

        let canPlay = true;
        if (activeMime && typeof audio.canPlayType === 'function') {
            try {
                canPlay = audio.canPlayType(activeMime) !== '';
            } catch {
                canPlay = true;
            }
        }

        const targetPosition = isSwitch ? previousPosition : 0;
        pendingRef.current = { position: targetPosition, resume: wasPlaying };
        switchingRef.current = isSwitch;
        playingRef.current = wasPlaying;
        loadedUrlRef.current = activeUrl;

        setSupported(canPlay);
        setErrored(false);
        setPlaying(wasPlaying);
        setBuffering(wasPlaying);
        setDuration(nextFallback);
        setTime(Math.min(targetPosition, nextFallback > 0 ? nextFallback : targetPosition));

        audio.src = activeUrl;
        audio.load();

        return () => {
            clearBufferingTimer();
        };
    }, [activeDurationSec, activeMime, activeUrl, clearBufferingTimer]);

    const syncDuration = () => {
        const audio = audioRef.current;
        if (!audio) {
            return;
        }

        if (Number.isFinite(audio.duration) && audio.duration > 0) {
            setDuration(audio.duration);
        } else {
            const fallback = fallbackDuration(activeCopyRef.current);
            if (fallback > 0) {
                setDuration(fallback);
            }
        }
    };

    const togglePlay = () => {
        const audio = audioRef.current;
        if (!audio || errored || !activeCopy) {
            return;
        }

        if (audio.paused) {
            const result = audio.play();
            if (result && typeof result.catch === 'function') {
                result.catch(() => {
                    endBuffering();
                    if (audio.error) {
                        setErrored(true);
                        setPlaying(false);
                        playingRef.current = false;
                    }
                });
            }
        } else {
            audio.pause();
        }
    };

    const seekTo = (next: number) => {
        const audio = audioRef.current;
        const fallback = fallbackDuration(activeCopyRef.current);
        const max = duration > 0 ? duration : fallback;
        const clamped = Math.max(0, Math.min(max > 0 ? max : 0, next));
        setTime(clamped);
        pendingRef.current.position = clamped;
        if (audio && audio.readyState > 0) {
            try {
                audio.currentTime = clamped;
            } catch {
                // The browser may reject seeking before metadata is ready.
            }
        }
    };

    const displayDuration = duration > 0 ? duration : activeDurationSec;
    const rangeMax = displayDuration > 0 ? displayDuration : 1;
    const rangeValue = Math.min(Math.max(time, 0), rangeMax);
    const activeLabel = activeCopy
        ? `copy ${copies.findIndex((copy) => copy.trackId === activeCopy.trackId) + 1}`
        : 'this copy';

    const handleLoadedMetadata = () => {
        const audio = audioRef.current;
        if (!audio) {
            return;
        }

        const fallback = fallbackDuration(activeCopyRef.current);
        const nextDuration = Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : fallback;
        const pending = pendingRef.current;
        const maxPosition = nextDuration > 0 ? nextDuration : pending.position;
        const clamped = Math.max(0, Math.min(pending.position, maxPosition));

        setDuration(nextDuration);
        setTime(clamped);
        if (clamped > 0 && audio.readyState > 0) {
            try {
                audio.currentTime = clamped;
            } catch {
                // Ignore rejected seeks on unusual media elements.
            }
        }

        switchingRef.current = false;
        if (pending.resume) {
            const result = audio.play();
            if (result && typeof result.catch === 'function') {
                result.catch(() => {
                    if (audio.error) {
                        setErrored(true);
                    }
                    setPlaying(false);
                    playingRef.current = false;
                    endBuffering();
                });
            }
        } else {
            playingRef.current = false;
            setPlaying(false);
            endBuffering();
        }
    };

    return (
        <Card>
            <CardHeader>
                <CardTitle>Listen and compare</CardTitle>
                <CardDescription>
                    Switch copies while playing to hear encoding differences at the same position.
                </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
                <ToggleGroup
                    value={[String(activeTrackId)]}
                    onValueChange={(values) => {
                        const next = values[0];
                        if (next) {
                            onActiveChange(Number(next));
                        }
                    }}
                    deselectable={false}
                    aria-label="Copy to listen to"
                    className="flex flex-wrap"
                >
                    {copies.map((copy, index) => (
                        <ToggleGroupItem
                            key={copy.trackId}
                            value={String(copy.trackId)}
                            variant="outline"
                            size="sm"
                            aria-label={`Listen to copy ${index + 1}, ${copy.filename}${copy.recommended ? ', recommended' : ''}`}
                            className="h-11 px-3"
                        >
                            {copy.recommended && <Check aria-hidden="true" className="text-ok" />}
                            <span>Copy {index + 1}</span>
                            <span className="font-mono text-xs text-muted-foreground">{copy.format || 'Audio'}</span>
                        </ToggleGroupItem>
                    ))}
                </ToggleGroup>

                {activeCopy && (
                    <p className="truncate text-sm text-muted-foreground">
                        Playing <span className="font-medium text-foreground">{activeCopy.filename}</span>
                    </p>
                )}

                <div className="flex items-center gap-3">
                    <Tooltip>
                        <TooltipTrigger
                            render={
                                <Button
                                    type="button"
                                    size="icon"
                                    onClick={togglePlay}
                                    disabled={errored || !activeCopy}
                                    aria-label={
                                        playing
                                            ? `Pause ${activeCopy?.filename ?? ''}`
                                            : `Play ${activeCopy?.filename ?? ''}`
                                    }
                                    className="size-11 shrink-0 rounded-full"
                                />
                            }
                        >
                            {buffering ? (
                                <Spinner aria-hidden="true" />
                            ) : playing ? (
                                <Pause aria-hidden="true" className="fill-current" />
                            ) : (
                                <Play aria-hidden="true" className="fill-current" />
                            )}
                        </TooltipTrigger>
                        <TooltipContent>{playing ? 'Pause' : 'Play'}</TooltipContent>
                    </Tooltip>

                    <span className="shrink-0 text-xs text-muted-foreground tabular-nums sm:text-sm">
                        {formatDuration(time)} / {formatDuration(displayDuration)}
                    </span>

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

                    <Tooltip>
                        <TooltipTrigger
                            render={
                                <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon"
                                    onClick={() => setMuted((current) => !current)}
                                    aria-label={muted ? 'Unmute' : 'Mute'}
                                    aria-pressed={muted}
                                    className="hidden size-11 shrink-0 sm:inline-flex"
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

                <audio
                    ref={audioRef}
                    preload="metadata"
                    className="sr-only"
                    onLoadedMetadata={handleLoadedMetadata}
                    onDurationChange={syncDuration}
                    onTimeUpdate={(event) => {
                        const audio = event.currentTarget;
                        if (Number.isFinite(audio.currentTime)) {
                            setTime(audio.currentTime);
                            pendingRef.current.position = audio.currentTime;
                        }
                    }}
                    onPlay={() => {
                        playingRef.current = true;
                        switchingRef.current = false;
                        setPlaying(true);
                        endBuffering();
                    }}
                    onPause={() => {
                        if (switchingRef.current) {
                            return;
                        }
                        playingRef.current = false;
                        setPlaying(false);
                        endBuffering();
                    }}
                    onEnded={() => {
                        playingRef.current = false;
                        switchingRef.current = false;
                        setPlaying(false);
                        endBuffering();
                        const nextDuration =
                            audioRef.current && Number.isFinite(audioRef.current.duration)
                                ? audioRef.current.duration
                                : displayDuration;
                        setTime(nextDuration);
                    }}
                    onWaiting={beginBuffering}
                    onSeeking={beginBuffering}
                    onSeeked={(event) => {
                        const audio = event.currentTarget;
                        switchingRef.current = false;
                        if (Number.isFinite(audio.currentTime)) {
                            setTime(audio.currentTime);
                        }
                        endBuffering();
                    }}
                    onCanPlay={endBuffering}
                    onPlaying={endBuffering}
                    onError={() => {
                        switchingRef.current = false;
                        playingRef.current = false;
                        setErrored(true);
                        setPlaying(false);
                        endBuffering();
                    }}
                />
                <span className="sr-only" aria-live="polite">
                    {activeCopy ? `Selected ${activeLabel}` : ''}
                </span>
            </CardContent>
        </Card>
    );
}
