import {createContext, useCallback, useContext, useEffect, useState, type ReactNode} from 'react';
import {login as apiLogin, logout as apiLogout, refresh} from './api';
import type {User} from './types';

type Auth = {user: User | null; ready: boolean; signIn: (email: string, password: string) => Promise<void>; signOut: () => Promise<void>};
const AuthContext = createContext<Auth | null>(null);

export function AuthProvider({children}: {children: ReactNode}) {
  const [user, setUser] = useState<User | null>(null);
  const [ready, setReady] = useState(false);
  useEffect(() => {
    // Email links carry one-time tokens; never trade the cookie for a session on those pages.
    if (window.location.pathname === '/auth/confirm' || window.location.pathname === '/auth/password') {
      setReady(true);
      return;
    }
    refresh().then(value => {
      setUser(value);
      setReady(true);
    });
  }, []);
  const signIn = useCallback(async (email: string, password: string) => setUser(await apiLogin(email, password)), []);
  const signOut = useCallback(async () => {
    try {
      await apiLogout();
    } finally {
      setUser(null);
    }
  }, []);
  return <AuthContext.Provider value={{user, ready, signIn, signOut}}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const value = useContext(AuthContext);
  if (!value) throw new Error('useAuth outside AuthProvider');
  return value;
}
