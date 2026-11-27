import { useState, type FormEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import { Compass, KeyRound, Lock, User } from 'lucide-react';
import { listOidcProviders, login, startOidcLogin } from '../client/sdk.gen';
import { Button, ThemeLangControls } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { setStoredToken, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { OIDC_PROVIDER_STORAGE_KEY } from './OidcCallbackPage';

export function LoginPage() {
  const { setToken } = useAuth();
  const { t } = useI18n();
  const navigate = useNavigate();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [pendingProvider, setPendingProvider] = useState('');

  const oidcQuery = useQuery({
    queryKey: ['oidc', 'providers', 'public'],
    retry: false,
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const enabledProviders = (oidcQuery.data?.items ?? []).filter((p) => p.enabled);

  const loginMutation = useMutation({
    mutationFn: async () => {
      // Clear any expired stored session before exchanging credentials.
      setStoredToken(null);
      return unwrap(await login({ body: { username, password } }));
    },
    onSuccess: (res) => {
      setToken(res.token);
      navigate('/', { replace: true });
    },
  });

  const ssoMutation = useMutation({
    mutationFn: async (provider: string) => {
      setPendingProvider(provider);
      const res = unwrap(await startOidcLogin({ path: { provider } }));
      sessionStorage.setItem(OIDC_PROVIDER_STORAGE_KEY, provider);
      return res;
    },
    onSuccess: (res) => {
      window.location.href = res.authorizationUrl;
    },
    onError: () => {
      setPendingProvider('');
    },
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    loginMutation.mutate();
  };

  return (
    <div
      className="relative flex h-dvh flex-col items-center justify-center overflow-y-auto px-4"
      style={{ backgroundColor: 'var(--bg-app)' }}
    >
      <div className="absolute top-4 right-5">
        <ThemeLangControls />
      </div>

      <div
        className="w-full max-w-sm rounded-xl border p-6"
        style={{
          backgroundColor: 'var(--bg-surface)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="mb-5 flex items-center gap-2.5">
          <span
            className="flex h-7 w-7 items-center justify-center rounded-md text-white"
            style={{ backgroundColor: 'var(--accent)' }}
          >
            <svg viewBox="0 0 24 24" className="h-4 w-4" fill="none" stroke="currentColor" strokeWidth="2.3">
              <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" strokeLinejoin="round" />
              <path d="M12 22V12M3 7l9 5 9-5" strokeLinejoin="round" />
            </svg>
          </span>
          <div>
            <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
              {t('login.title')}
            </h1>
            <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('brand.subtitle')}
            </p>
          </div>
        </div>

        <form onSubmit={handleSubmit} className="space-y-3.5">
          <TextInput
            label={t('login.username')}
            value={username}
            onChange={setUsername}
            required
            placeholder={t('login.usernamePlaceholder')}
            leftIcon={<User className="h-3.5 w-3.5" />}
          />
          <TextInput
            label={t('login.password')}
            type="password"
            value={password}
            onChange={setPassword}
            required
            placeholder={t('login.passwordPlaceholder')}
            leftIcon={<Lock className="h-3.5 w-3.5" />}
          />

          {loginMutation.isError && (
            <div
              className="rounded-md border px-2.5 py-2 text-xs"
              style={{
                borderColor: 'var(--status-danger-border)',
                backgroundColor: 'var(--status-danger-bg)',
                color: 'var(--status-danger-text)',
              }}
            >
              {loginMutation.error.message}
            </div>
          )}

          <Button type="submit" variant="primary" disabled={loginMutation.isPending} className="w-full">
            {loginMutation.isPending ? t('login.submitting') : t('login.submit')}
          </Button>
        </form>

        {enabledProviders.length > 0 && (
          <div className="mt-4 space-y-2.5">
            <div className="flex items-center gap-2.5">
              <div className="h-px flex-1" style={{ backgroundColor: 'var(--border-subtle)' }} />
              <span className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                {t('login.ssoDivider')}
              </span>
              <div className="h-px flex-1" style={{ backgroundColor: 'var(--border-subtle)' }} />
            </div>

            {ssoMutation.isError && (
              <div
                className="rounded-md border px-2.5 py-2 text-xs"
                style={{
                  borderColor: 'var(--status-danger-border)',
                  backgroundColor: 'var(--status-danger-bg)',
                  color: 'var(--status-danger-text)',
                }}
              >
                {ssoMutation.error.message}
              </div>
            )}

            <div className="space-y-2">
              {enabledProviders.map((provider) => {
                const isRedirecting = ssoMutation.isPending && pendingProvider === provider.name;
                return (
                  <Button
                    key={provider.id}
                    type="button"
                    variant="secondary"
                    disabled={ssoMutation.isPending}
                    onClick={() => ssoMutation.mutate(provider.name)}
                    className="w-full"
                  >
                    <KeyRound className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                    {isRedirecting
                      ? t('login.ssoRedirecting', { provider: provider.name })
                      : t('login.ssoContinue', { provider: provider.name })}
                  </Button>
                );
              })}
            </div>
          </div>
        )}

        <div
          className="mt-4 border-t pt-3.5 text-center"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <Link
            to="/public"
            className="inline-flex items-center gap-1.5 text-xs font-medium transition-colors hover:underline"
            style={{ color: 'var(--text-secondary)' }}
          >
            <Compass className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
            {t('login.backPublic')}
          </Link>
        </div>
      </div>
    </div>
  );
}
