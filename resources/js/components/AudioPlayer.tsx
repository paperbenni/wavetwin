import { Loader2, Pause, Play, Volume2, VolumeX } from 'lucide-react';
import { useCallback, useEffect, useRef, useState, type CSSProperties, type KeyboardEvent } from 'react';
import { useAudioDeck } from '@/components/AudioDeck';
import { formatDuration } from '@/lib/format';

interface AudioPlayerProps {
    id: string | number;
    src: string;
    filename: string;
    format?: string;
    mime?: string;
    durationSec?: number;
}

export function AudioPlayer({ id, src, filename, format, mime, durationSec }: AudioPlayerProps) {
    const audioRef = useRef<HTMLAudioElement>(null);
    const deck = useAudioDeck();
    const activeId = deck?.activeId ?? null;

    const fallbackDuration =
        typeof durationSec === 'number' && Number.isFinite(durationSec) && durationSec > 0 ? durationSec : 0;

    const [playing, setPlaying] = useState(false);
    const [time, setTime] = useState(0);
    const [duration, setDuration] = useState(fallbackDuration);
    const [muted, setMuted] = useState(false);
    const [errored, setErrored] = useState(false);
    const [supported, setSupported] = useState<boolean | null>(null);
    const [buffering, setBuffering] = useState(false);

    const bufferingTimer = useRef<number | null>(null);
    const scrubbing = useRef(false);

    useEffect(() => {
        setDuration((current) => (current > 0 ? current : fallbackDuration));
    }, [fallbackDuration]);

    useEffect(() => {
        if (!src) {
            setErrored(true);
            return;
        }

        const audio = audioRef.current;
        if (!audio || !mime) {
            setSupported(true);
            return;
        }

        try {
            setSupported(audio.canPlayType(mime) !== '');
        } catch {
            setSupported(true);
        }
    }, [mime, src]);

    useEffect(() => {
        if (!deck || activeId === null || activeId === id) {
            return;
        }

        const audio = audioRef.current;
        if (audio && !audio.paused) {
            audio.pause();
        }
    }, [activeId, deck, id]);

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

    const syncDuration = () => {
        const audio = audioRef.current;
        if (!audio) {
            return;
        }

        if (Number.isFinite(audio.duration) && audio.duration > 0) {
            setDuration(audio.duration);
        } else if (fallbackDuration > 0) {
            setDuration(fallbackDuration);
        }
    };

    const togglePlay = () => {
        const audio = audioRef.current;
        if (!audio || errored) {
            return;
        }

        if (audio.paused) {
            deck?.setActive(id);
            const result = audio.play();
            if (result && typeof result.catch === 'function') {
                result.catch(() => {
                    endBuffering();
                    if (audio.error) {
                        setErrored(true);
                    }
                });
            }
        } else {
            audio.pause();
        }
    };

    const seekTo = (next: number) => {
        const audio = audioRef.current;
        const max = duration > 0 ? duration : fallbackDuration;
        const clamped = Math.max(0, Math.min(max > 0 ? max : 0, next));
        setTime(clamped);
        if (audio) {
            try {
                audio.currentTime = clamped;
            } catch {
                // The browser may reject seeking before metadata is ready.
            }
        }
    };

    const handleRangeChange = (next: number) => {
        scrubbing.current = true;
        seekTo(next);
    };

    const handleRangeKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
        const max = duration > 0 ? duration : fallbackDuration;
        let next: number | null = null;

        if (event.key === 'ArrowLeft') {
            next = Math.max(0, time - 5);
        } else if (event.key === 'ArrowRight') {
            next = Math.min(max, time + 5);
        } else if (event.key === 'Home') {
            next = 0;
        } else if (event.key === 'End') {
            next = max;
        }

        if (next === null) {
            return;
        }

        event.preventDefault();
        scrubbing.current = false;
        seekTo(next);
    };

    const displayDuration = duration > 0 ? duration : fallbackDuration;
    const rangeMax = displayDuration > 0 ? displayDuration : 0.1;
    const rangeValue = Math.min(Math.max(time, 0), rangeMax);
    const progress = displayDuration > 0 ? Math.min(100, Math.max(0, (rangeValue / displayDuration) * 100)) : 0;

    if (errored) {
        return (
            <div>
                <div className="rounded-lg border border-border bg-muted/50 px-3 py-2.5 text-[13px] leading-[1.45] text-muted-foreground">
                    This file can't be played in this browser.
                </div>
                <audio ref={audioRef} preload="metadata" src={src || undefined} className="sr-only" />
            </div>
        );
    }

    return (
        <div className="flex flex-col gap-1">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5 sm:flex-nowrap">
                <button
                    type="button"
                    onClick={togglePlay}
                    aria-label={playing ? `Pause ${filename}` : `Play ${filename}`}
                    title={playing ? `Pause ${filename}` : `Play ${filename}`}
                    aria-pressed={playing}
                    className="inline-flex size-11 shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground transition-fast hover:bg-primary/90"
                >
                    {buffering ? (
                        <Loader2 aria-hidden="true" className="size-4 animate-spin" />
                    ) : playing ? (
                        <Pause aria-hidden="true" className="size-4 fill-current" />
                    ) : (
                        <Play aria-hidden="true" className="size-4 fill-current" />
                    )}
                </button>
                <span className="shrink-0 whitespace-nowrap text-[13px] text-muted-foreground tnum">
                    {formatDuration(time)} / {formatDuration(displayDuration)}
                </span>
                <input
                    type="range"
                    className="audio-range min-w-[72px] flex-1 basis-20"
                    min={0}
                    max={rangeMax}
                    step={0.1}
                    value={rangeValue}
                    aria-label={`Seek ${filename}`}
                    aria-valuetext={`${formatDuration(rangeValue)} of ${formatDuration(displayDuration)}`}
                    style={{ '--seek-progress': `${progress}%` } as CSSProperties}
                    onChange={(event) => handleRangeChange(Number(event.target.value))}
                    onPointerDown={() => {
                        scrubbing.current = true;
                    }}
                    onPointerUp={() => {
                        scrubbing.current = false;
                    }}
                    onTouchStart={() => {
                        scrubbing.current = true;
                    }}
                    onTouchEnd={() => {
                        scrubbing.current = false;
                    }}
                    onBlur={() => {
                        scrubbing.current = false;
                    }}
                    onKeyDown={handleRangeKeyDown}
                />
                <button
                    type="button"
                    onClick={() => {
                        const audio = audioRef.current;
                        const next = !muted;
                        if (audio) {
                            audio.muted = next;
                        }
                        setMuted(next);
                    }}
                    aria-label={muted ? 'Unmute' : 'Mute'}
                    title={muted ? 'Unmute' : 'Mute'}
                    aria-pressed={muted}
                    className="hidden size-11 shrink-0 items-center justify-center rounded-full text-muted-foreground transition-fast hover:bg-accent hover:text-foreground sm:inline-flex"
                >
                    {muted ? (
                        <VolumeX aria-hidden="true" className="size-[18px]" />
                    ) : (
                        <Volume2 aria-hidden="true" className="size-[18px]" />
                    )}
                </button>
            </div>
            {supported === false && (
                <p className="text-[12px] leading-[1.4] text-muted-foreground">
                    {format
                        ? `Your browser may not play ${format} files. Another copy may play.`
                        : 'Your browser may not play this file. Another copy may play.'}
                </p>
            )}
            <audio
                ref={audioRef}
                preload="metadata"
                src={src || undefined}
                className="sr-only"
                onLoadedMetadata={syncDuration}
                onDurationChange={syncDuration}
                onTimeUpdate={(event) => {
                    if (!scrubbing.current) {
                        setTime(event.currentTarget.currentTime);
                    }
                }}
                onPlay={() => {
                    setPlaying(true);
                    deck?.setActive(id);
                    endBuffering();
                }}
                onPause={() => {
                    setPlaying(false);
                    endBuffering();
                }}
                onEnded={() => {
                    setPlaying(false);
                    scrubbing.current = false;
                    endBuffering();
                    setTime(displayDuration);
                }}
                onWaiting={beginBuffering}
                onSeeking={beginBuffering}
                onSeeked={(event) => {
                    scrubbing.current = false;
                    const audio = event.currentTarget;
                    if (Number.isFinite(audio.currentTime)) {
                        setTime(audio.currentTime);
                    }
                    endBuffering();
                }}
                onCanPlay={endBuffering}
                onPlaying={endBuffering}
                onError={() => {
                    setErrored(true);
                    setPlaying(false);
                    endBuffering();
                }}
            />
        </div>
    );
}
