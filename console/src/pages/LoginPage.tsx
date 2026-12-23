import { useState, type FormEvent } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import { ArrowRight, Compass, KeyRound, Lock, User } from 'lucide-react';
import loginVaultDark from '../assets/login-vault-dark.jpg';
import loginVaultLight from '../assets/login-vault-light.jpg';
import { getHealth, listOidcProviders, login, startOidcLogin } from '../client/sdk.gen';
import { BrandLogo } from '../components/ui/BrandLogo';
import { Button, ThemeLangControls } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { StatusBadge } from '../components/ui/StatusBadge';
import { setStoredToken, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useBranding } from '../lib/branding';
import { useI18n } from '../lib/i18n';
import { useTheme } from '../lib/theme';
import { directoryReturn, directoryReturnKey } from '../lib/directoryLinks';
import { OIDC_PROVIDER_STORAGE_KEY } from './OidcCallbackPage';

export function LoginPage() {
  const { setToken } = useAuth();
  const { branding } = useBranding();
  const { resolved } = useTheme();
  const { t } = useI18n();
  const navigate = useNavigate();
  const location = useLocation();
  const destination = directoryReturn(location.pathname + location.search);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [pendingProvider, setPendingProvider] = useState('');

  const isDark = resolved === 'dark';

  const healthQuery = useQuery({
    queryKey: ['health'],
    retry: false,
    staleTime: 60_000,
    queryFn: async () => unwrap(await getHealth()),
  });

  const oidcQuery = useQuery({
    queryKey: ['oidc', 'providers', 'public'],
    retry: false,
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const enabledProviders = (oidcQuery.data?.items ?? []).filter((p) => p.enabled);

  const loginMutation = useMutation({
    mutationFn: async () => {
      setStoredToken(null);
      return unwrap(await login({ body: { username, password } }));
    },
    onSuccess: (res) => {
      setToken(res.token);
      navigate(destination, { replace: true });
    },
  });

  const ssoMutation = useMutation({
    mutationFn: async (provider: string) => {
      setPendingProvider(provider);
      const res = unwrap(await startOidcLogin({ path: { provider } }));
      sessionStorage.setItem(OIDC_PROVIDER_STORAGE_KEY, provider);
      if (destination === '/') sessionStorage.removeItem(directoryReturnKey);
      else sessionStorage.setItem(directoryReturnKey, destination);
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

  const versionLabel = healthQuery.data?.version
    ? healthQuery.data.version.startsWith('v')
      ? healthQuery.data.version
      : `v${healthQuery.data.version}`
    : '';

  return (
    <div
      className="grid min-h-dvh w-screen grid-cols-1 overflow-y-auto lg:grid-cols-2"
      style={{ backgroundColor: 'var(--bg-surface)' }}
    >
      {/* Left 50%: Pure inset architectural gallery panel (desktop) */}
      <section className="hidden p-3 lg:flex">
        <div
          className="relative flex h-full w-full flex-col justify-between overflow-hidden rounded-2xl border"
          style={{
            backgroundColor: isDark ? '#0b0c0e' : '#eaebef',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <img
            src={loginVaultDark}
            alt=""
            aria-hidden="true"
            className={`pointer-events-none absolute inset-0 h-full w-full object-cover object-center transition-opacity duration-500 ${
              isDark ? 'opacity-100' : 'opacity-0'
            }`}
          />
          <img
            src={loginVaultLight}
            alt=""
            aria-hidden="true"
            className={`pointer-events-none absolute inset-0 h-full w-full object-cover object-center transition-opacity duration-500 ${
              isDark ? 'opacity-0' : 'opacity-100'
            }`}
          />

          {/* Top-left bare brand mark + site name */}
          <div className="relative z-10 flex items-center gap-2.5 p-7">
            <BrandLogo size={26} className="shrink-0" />
            <span
              className="truncate text-[15px] font-semibold tracking-[-0.02em]"
              style={{ color: 'var(--text-primary)' }}
            >
              {branding.siteName}
            </span>
          </div>

          {/* Bottom quiet tagline + public portal link */}
          <div className="relative z-10 flex items-center justify-between gap-4 px-7 pb-6">
            <span
              className="truncate text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              {branding.subtitle || t('brand.subtitle')}
            </span>
            <Link
              to="/public"
              className="inline-flex shrink-0 items-center gap-1 text-xs font-medium transition-opacity hover:opacity-80"
              style={{ color: 'var(--text-primary)' }}
            >
              <span>{t('login.backPublic')}</span>
              <ArrowRight className="h-3.5 w-3.5" />
            </Link>
          </div>
        </div>
      </section>

      {/* Right 50%: Crisp minimalist sign-in surface */}
      <main
        className="flex flex-col justify-between px-6 py-6 sm:px-10 lg:px-14"
        style={{ backgroundColor: 'var(--bg-surface)' }}
      >
        <div className="flex items-center justify-between">
          <div className="flex items-center gap-2 lg:invisible">
            <BrandLogo size={24} className="shrink-0" />
            <span
              className="truncate text-[14px] font-semibold tracking-tight"
              style={{ color: 'var(--text-primary)' }}
            >
              {branding.siteName}
            </span>
          </div>
          <ThemeLangControls />
        </div>

        <div className="mx-auto my-auto w-full max-w-[360px] py-8">
          <div className="mb-6 flex items-center gap-2.5 lg:hidden">
            <BrandLogo size={28} className="shrink-0" />
            <span
              className="truncate text-[16px] font-semibold tracking-[-0.02em]"
              style={{ color: 'var(--text-primary)' }}
            >
              {branding.siteName}
            </span>
          </div>

          <div className="mb-6">
            <h1
              className="text-[22px] font-semibold tracking-[-0.025em]"
              style={{ color: 'var(--text-primary)' }}
            >
              {t('login.cardTitle')}
            </h1>
            <p className="mt-1.5 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
              {t('login.localLdapHint')}
            </p>
          </div>

          <form onSubmit={handleSubmit} className="space-y-4">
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
                className="rounded-md border px-3 py-2 text-xs"
                style={{
                  borderColor: 'var(--status-danger-border)',
                  backgroundColor: 'var(--status-danger-bg)',
                  color: 'var(--status-danger-text)',
                }}
              >
                {loginMutation.error.message}
              </div>
            )}

            <Button type="submit" variant="primary" disabled={loginMutation.isPending} className="h-9 w-full">
              {loginMutation.isPending ? t('login.submitting') : t('login.submit')}
            </Button>
          </form>

          {enabledProviders.length > 0 && (
            <div className="mt-6 space-y-3">
              <div className="flex items-center gap-2.5">
                <div className="h-px flex-1" style={{ backgroundColor: 'var(--border-subtle)' }} />
                <span className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                  {t('login.ssoDivider')}
                </span>
                <div className="h-px flex-1" style={{ backgroundColor: 'var(--border-subtle)' }} />
              </div>

              {ssoMutation.isError && (
                <div
                  className="rounded-md border px-3 py-2 text-xs"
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
                      className="h-9 w-full"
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
            className="mt-6 border-t pt-4 text-center lg:hidden"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <Link
              to="/public"
              className="inline-flex items-center gap-1.5 text-xs font-medium transition-colors hover:underline"
              style={{ color: 'var(--text-secondary)' }}
            >
              <Compass className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
              {t('login.backPublic')}
            </Link>
          </div>
        </div>

        <div className="flex items-center justify-between text-[11px]">
          <StatusBadge tone={healthQuery.data ? 'success' : 'neutral'} variant="dot">
            {healthQuery.data ? t('login.instanceOnline') : t('login.instanceChecking')}
          </StatusBadge>
          {versionLabel && (
            <span className="font-mono" style={{ color: 'var(--text-muted)' }}>
              {versionLabel}
            </span>
          )}
        </div>
      </main>
    </div>
  );
}
