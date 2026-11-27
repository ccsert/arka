import { createContext, useContext, useEffect, useState, type ReactNode } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { getCurrentPrincipal } from '../client/sdk.gen';
import type { CurrentPrincipal } from '../client/types.gen';
import { ApiError, getStoredToken, setStoredToken, unwrap } from './api';

interface AuthContextValue {
  principal: CurrentPrincipal | null;
  loading: boolean;
  hasToken: boolean;
  setToken: (token: string) => void;
  logout: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [token, setTokenState] = useState<string>(() => getStoredToken());
  const qc = useQueryClient();

  const meQuery = useQuery({
    queryKey: ['auth', 'me', token],
    enabled: Boolean(token),
    retry: false,
    queryFn: async () => unwrap(await getCurrentPrincipal()),
  });

  // Automatically evict expired or revoked tokens from localStorage so guest views & re-login never get stuck on 401.
  useEffect(() => {
    if (!token) return;
    const isUnauthorized = meQuery.error instanceof ApiError && meQuery.error.status === 401;
    const isUnauthenticated = meQuery.isSuccess && !meQuery.data?.authenticated;
    if (isUnauthorized || isUnauthenticated) {
      setStoredToken(null);
      setTokenState('');
      void qc.invalidateQueries();
    }
  }, [token, meQuery.error, meQuery.isSuccess, meQuery.data, qc]);

  const setToken = (next: string) => {
    setStoredToken(next);
    setTokenState(next);
    void qc.invalidateQueries();
  };

  const logout = () => {
    setStoredToken(null);
    setTokenState('');
    qc.clear();
  };

  return (
    <AuthContext.Provider
      value={{
        principal: meQuery.data?.authenticated ? meQuery.data : null,
        loading: Boolean(token) && meQuery.isLoading,
        hasToken: Boolean(token),
        setToken,
        logout,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used inside AuthProvider');
  return ctx;
}
