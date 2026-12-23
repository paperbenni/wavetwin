import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';
import type { GroupCopy } from '@/lib/types';

function fallbackDuration(copy: GroupCopy | undefined): number {
    return copy && Number.isFinite(copy.durationSec) && copy.durationSec > 0 ? copy.durationSec : 0;
}

function clampPosition(position: number, duration: number): number {
    const max = duration > 0 ? duration : 0;
    return Math.max(0, Math.min(max > 0 ? max : position, position));
}

interface UseComparisonAudioOptions {
    copies: GroupCopy[];
    activeId: number;
    onActiveChange: (trackId: number) => void;
    resetKey?: string;
}

export interface ComparisonAudioController {
    audioRef: RefObject<HTMLAudioElement | null>;
    audioHandlers: {
        onLoadedMetadata: () => void;
        onDurationChange: () => void;
        onTimeUpdate: () => void;
        onPlay: () => void;
        onPause: () => void;
        onEnded: () => void;
        onWaiting: () => void;
        onSeeking: () => void;
        onSeeked: () => void;
        onCanPlay: () => void;
        onPlaying: () => void;
        onError: () => void;
    };
    activeCopy: GroupCopy | undefined;
    activeIndex: number;
    playing: boolean;
    buffering: boolean;
    time: number;
    duration: number;
    displayDuration: number;
    muted: boolean;
    errored: boolean;
    supported: boolean;
    togglePlay: () => void;
    toggleCopy: (trackId: number) => void;
    seekTo: (next: number) => void;
    toggleMute: () => void;
}

export function useComparisonAudio({
    copies,
    activeId,
    onActiveChange,
    resetKey,
}: UseComparisonAudioOptions): ComparisonAudioController {
    const activeCopy = copies.find((copy) => copy.trackId === activeId) ?? copies[0];
    const activeIndex = activeCopy ? copies.findIndex((copy) => copy.trackId === activeCopy.trackId) : -1;
    const activeTrackId = activeCopy?.trackId ?? 0;
    const activeUrl = activeCopy?.audioUrl ?? '';
    const activeMime = activeCopy?.mime ?? '';
    const activeDurationSec = fallbackDuration(activeCopy);

    const audioRef = useRef<HTMLAudioElement>(null);
    const activeCopyRef = useRef(activeCopy);
    activeCopyRef.current = activeCopy;
    const activeIdRef = useRef(activeTrackId);
    activeIdRef.current = activeTrackId;
    const onActiveChangeRef = useRef(onActiveChange);
    onActiveChangeRef.current = onActiveChange;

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
    const resetKeyRef = useRef(resetKey);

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
        if (!playingRef.current || bufferingTimer.current !== null) {
            return;
        }

        bufferingTimer.current = window.setTimeout(() => {
            bufferingTimer.current = null;
            setBuffering(true);
        }, 300);
    }, []);

    const attemptPlay = useCallback(
        (audio: HTMLAudioElement) => {
            const result = audio.play();
            if (result && typeof result.catch === 'function') {
                result.catch((error: unknown) => {
                    if (error instanceof DOMException && error.name === 'AbortError') {
                        return;
                    }
                    pendingRef.current.resume = false;
                    playingRef.current = false;
                    if (audio.error) {
                        setErrored(true);
                    }
                    setPlaying(false);
                    endBuffering();
                });
            }
        },
        [endBuffering],
    );

    useEffect(() => {
        return () => {
            clearBufferingTimer();
            switchingRef.current = true;
            audioRef.current?.pause();
        };
    }, [clearBufferingTimer]);

    useEffect(() => {
        const audio = audioRef.current;
        if (!audio) {
            return;
        }
        audio.muted = muted;
    }, [muted]);

    useEffect(() => {
        if (resetKeyRef.current === resetKey) {
            return;
        }
        resetKeyRef.current = resetKey;
        const audio = audioRef.current;
        playingRef.current = false;
        pendingRef.current = { position: 0, resume: false };
        loadedUrlRef.current = null;
        switchingRef.current = false;
        endBuffering();
        if (audio) {
            audio.pause();
        }
    }, [resetKey, endBuffering]);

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
        const shouldResume = isSwitch && playingRef.current;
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
        pendingRef.current = { position: targetPosition, resume: shouldResume };
        switchingRef.current = isSwitch;
        playingRef.current = shouldResume;
        loadedUrlRef.current = activeUrl;

        setSupported(canPlay);
        setErrored(false);
        setPlaying(shouldResume);
        setBuffering(shouldResume);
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

        if (playingRef.current) {
            playingRef.current = false;
            pendingRef.current.resume = false;
            setPlaying(false);
            endBuffering();
            if (!audio.paused) {
                audio.pause();
            }
            return;
        }

        playingRef.current = true;
        pendingRef.current.resume = true;
        setPlaying(true);
        attemptPlay(audio);
    };

    const toggleCopy = (trackId: number) => {
        if (trackId === activeIdRef.current) {
            togglePlay();
            return;
        }

        playingRef.current = true;
        onActiveChangeRef.current(trackId);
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

    const toggleMute = () => {
        setMuted((current) => !current);
    };

    const handleLoadedMetadata = () => {
        const audio = audioRef.current;
        if (!audio) {
            return;
        }

        const fallback = fallbackDuration(activeCopyRef.current);
        const nextDuration = Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : fallback;
        const pending = pendingRef.current;
        const clamped = clampPosition(pending.position, nextDuration);

        setDuration(nextDuration);
        setTime(clamped);
        pendingRef.current.position = clamped;
        if (clamped > 0 && audio.readyState > 0) {
            try {
                audio.currentTime = clamped;
            } catch {
                // Ignore rejected seeks on unusual media elements.
            }
        }

        switchingRef.current = false;
        if (pending.resume) {
            if (audio.paused) {
                attemptPlay(audio);
            }
        } else {
            playingRef.current = false;
            setPlaying(false);
            endBuffering();
        }
    };

    const handleTimeUpdate = () => {
        const audio = audioRef.current;
        if (audio && Number.isFinite(audio.currentTime)) {
            setTime(audio.currentTime);
            pendingRef.current.position = audio.currentTime;
        }
    };

    const handlePlay = () => {
        playingRef.current = true;
        switchingRef.current = false;
        pendingRef.current.resume = true;
        setPlaying(true);
        endBuffering();
    };

    const handlePause = () => {
        if (switchingRef.current) {
            return;
        }
        playingRef.current = false;
        pendingRef.current.resume = false;
        setPlaying(false);
        endBuffering();
    };

    const handleEnded = () => {
        const audio = audioRef.current;
        playingRef.current = false;
        switchingRef.current = false;
        pendingRef.current.resume = false;
        setPlaying(false);
        endBuffering();
        const fallback = fallbackDuration(activeCopyRef.current);
        const nextDuration = audio && Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : fallback;
        setTime(nextDuration);
        pendingRef.current.position = nextDuration;
    };

    const handleSeeked = () => {
        const audio = audioRef.current;
        switchingRef.current = false;
        if (audio && Number.isFinite(audio.currentTime)) {
            setTime(audio.currentTime);
            pendingRef.current.position = audio.currentTime;
        }
        endBuffering();
    };

    const handleError = () => {
        switchingRef.current = false;
        playingRef.current = false;
        pendingRef.current.resume = false;
        setErrored(true);
        setPlaying(false);
        endBuffering();
    };

    const displayDuration = duration > 0 ? duration : activeDurationSec;

    return {
        audioRef,
        audioHandlers: {
            onLoadedMetadata: handleLoadedMetadata,
            onDurationChange: syncDuration,
            onTimeUpdate: handleTimeUpdate,
            onPlay: handlePlay,
            onPause: handlePause,
            onEnded: handleEnded,
            onWaiting: beginBuffering,
            onSeeking: beginBuffering,
            onSeeked: handleSeeked,
            onCanPlay: endBuffering,
            onPlaying: endBuffering,
            onError: handleError,
        },
        activeCopy,
        activeIndex,
        playing,
        buffering,
        time,
        duration,
        displayDuration,
        muted,
        errored,
        supported,
        togglePlay,
        toggleCopy,
        seekTo,
        toggleMute,
    };
}
