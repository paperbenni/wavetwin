import { createContext, useContext, useMemo, useState, type ReactNode } from 'react';

type AudioDeckValue = {
    activeId: string | number | null;
    setActive: (id: string | number | null) => void;
};

const AudioDeckContext = createContext<AudioDeckValue | null>(null);

export function AudioDeckProvider({ children }: { children: ReactNode }) {
    const [activeId, setActiveId] = useState<string | number | null>(null);
    const value = useMemo(() => ({ activeId, setActive: setActiveId }), [activeId]);

    return <AudioDeckContext.Provider value={value}>{children}</AudioDeckContext.Provider>;
}

export function useAudioDeck(): AudioDeckValue | null {
    return useContext(AudioDeckContext);
}
