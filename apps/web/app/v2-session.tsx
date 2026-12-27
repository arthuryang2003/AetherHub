'use client';

import {createContext, useCallback, useContext, useEffect, useState, useSyncExternalStore} from 'react';
import {useRouter} from 'next/navigation';
import {api, cookieSession, watchCookieSession, type Capabilities} from './api-client';
import {EmailDialog} from './email-dialog';

const initialSession = {phase: 'restoring', session: null} as const;
const SessionContext = createContext<{
  capabilities: Capabilities | null;
  capabilityError: boolean;
  reloadCapabilities: () => void;
  signIn: (after?: () => void) => void;
} | null>(null);

export function useV2Session() {
  const context = useContext(SessionContext);
  const state = useSyncExternalStore(cookieSession.subscribe, cookieSession.snapshot, () => initialSession);
  if (!context) throw new Error('Email session provider missing');
  return {...context, ...state};
}

export function V2SessionProvider({children}: {children: React.ReactNode}) {
  const router = useRouter();
  const [capabilities, setCapabilities] = useState<Capabilities | null>(null);
  const [capabilityError, setCapabilityError] = useState(false);
  const [revision, setRevision] = useState(0);
  const [intent, setIntent] = useState<{after: () => void} | null>(null);

  useEffect(() => {
    const stop = watchCookieSession();
    void cookieSession.restore().then(() => cookieSession.keep());
    return stop;
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    setCapabilityError(false);
    api<Capabilities>('/capabilities', {signal: AbortSignal.any([controller.signal, AbortSignal.timeout(10000)])})
      .then(value => { if (!controller.signal.aborted) setCapabilities(value); })
      .catch(() => { if (!controller.signal.aborted) setCapabilityError(true); });
    return () => controller.abort();
  }, [revision]);

  const signIn = useCallback((after = () => router.push('/dashboard')) => {
    if (cookieSession.actor()) after();
    else setIntent({after});
  }, [router]);

  return <SessionContext.Provider value={{capabilities, capabilityError, reloadCapabilities: () => setRevision(value => value + 1), signIn}}>
    {children}
    {intent && <EmailDialog capabilities={capabilities} capabilityError={capabilityError} retryCapabilities={() => setRevision(value => value + 1)}
      close={() => setIntent(null)} complete={() => {
        setIntent(null);
        intent.after();
      }}/>}
  </SessionContext.Provider>;
}
