import { useState, type FormEvent } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import { ArrowRight, Compass, KeyRound, Lock, ShieldCheck, User } from 'lucide-react';
import { getHealth, listOidcProviders, login, startOidcLogin } from '../client/sdk.gen';
import { Button, ThemeLangControls } from '../components/ui/Button';
import { FormatIcon } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { StatusBadge } from '../components/ui/StatusBadge';
import { setStoredToken, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { OIDC_PROVIDER_STORAGE_KEY } from './OidcCallbackPage';

const CORE_ECOSYSTEM = [
  { key: 'maven', label: 'Maven' },
  { key: 'npm', label: 'npm' },
  { key: 'pypi', label: 'PyPI' },
  { key: 'oci', label: 'OCI' },
  { key: 'go', label: 'Go' },
  { key: 'cargo', label: 'Cargo' },
  { key: 'helm', label: 'Helm' },
  { key: 'nuget', label: 'NuGet' },
] as const;

export function LoginPage() {
  const { setToken } = useAuth();
  const { t } = useI18n();
  const navigate = useNavigate();
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [pendingProvider, setPendingProvider] = useState('');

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

  const versionLabel = healthQuery.data?.version
    ? healthQuery.data.version.startsWith('v')
      ? healthQuery.data.version
      : `v${healthQuery.data.version}`
    : '';

  return (
    <div
      className="relative flex h-dvh flex-col overflow-y-auto"
      style={{ backgroundColor: 'var(--bg-app)' }}
    >
      {/* Top utility controls */}
      <div className="flex shrink-0 items-center justify-between px-6 py-4">
        <div className="flex items-center gap-2 lg:invisible">
          <ArkaLogoMark />
          <span className="text-[14px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            Arka
          </span>
        </div>
        <ThemeLangControls />
      </div>

      {/* Main split container */}
      <div className="mx-auto flex w-full max-w-5xl flex-1 items-center px-6 pb-10">
        <div
          className="grid w-full grid-cols-1 overflow-hidden rounded-xl border lg:grid-cols-12"
          style={{
            backgroundColor: 'var(--bg-surface)',
            borderColor: 'var(--border-subtle)',
            boxShadow: 'var(--shadow-canvas)',
          }}
        >
          {/* Left Precision Vault Identity Panel (desktop only) */}
          <div
            className="hidden flex-col justify-between border-r p-8 lg:col-span-7 lg:flex"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <div className="space-y-6">
              {/* Brand header + live status */}
              <div className="flex items-center justify-between gap-3">
                <div className="flex items-center gap-2.5">
                  <ArkaLogoMark size="md" />
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="text-[16px] font-semibold tracking-[-0.02em]" style={{ color: 'var(--text-primary)' }}>
                        Arka
                      </span>
                      {versionLabel && (
                        <span
                          className="rounded border px-1.5 py-0.25 font-mono text-[10px]"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-surface)',
                            color: 'var(--text-muted)',
                          }}
                        >
                          {versionLabel}
                        </span>
                      )}
                    </div>
                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {t('login.vaultBadge')}
                    </div>
                  </div>
                </div>

                {healthQuery.data ? (
                  <StatusBadge tone="success">
                    {t('login.instanceOnline')}
                  </StatusBadge>
                ) : (
                  <StatusBadge tone="neutral">
                    {t('login.instanceChecking')}
                  </StatusBadge>
                )}
              </div>

              {/* Headline */}
              <div className="space-y-2.5 pt-2">
                <h2
                  className="text-[24px] leading-snug font-semibold tracking-[-0.025em]"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {t('login.heroHeadline')}
                </h2>
                <p className="max-w-lg text-[13px] leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
                  {t('login.heroDesc')}
                </p>
              </div>

              {/* Restrained monochrome protocol ecosystem strip */}
              <div className="space-y-2.5 pt-2">
                <div className="flex items-center justify-between text-[11px] font-medium uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
                  <span>{t('login.ecosystemLabel')}</span>
                  <span className="font-mono normal-case">{t('login.ecosystemMore')}</span>
                </div>
                <div className="grid grid-cols-4 gap-2">
                  {CORE_ECOSYSTEM.map((item) => (
                    <div
                      key={item.key}
                      className="flex items-center gap-2 rounded-md border px-2.5 py-2"
                      style={{
                        backgroundColor: 'var(--bg-surface)',
                        borderColor: 'var(--border-subtle)',
                        color: 'var(--text-secondary)',
                      }}
                    >
                      <FormatIcon format={item.key} size="sm" monochrome />
                      <span className="truncate font-mono text-[11px] font-medium">
                        {item.label}
                      </span>
                    </div>
                  ))}
                </div>
              </div>
            </div>

            {/* Bottom Public Portal entry */}
            <div
              className="mt-8 flex items-center justify-between border-t pt-5"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <span className="inline-flex items-center gap-1.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                <ShieldCheck className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                {t('brand.subtitle')}
              </span>
              <Link
                to="/public"
                className="inline-flex items-center gap-1.5 rounded-md border px-3 py-1.5 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-strong)',
                  color: 'var(--text-primary)',
                }}
              >
                <Compass className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                <span>{t('login.backPublic')}</span>
                <ArrowRight className="h-3 w-3 opacity-60" />
              </Link>
            </div>
          </div>

          {/* Right Minimalist Sign-In Card */}
          <div className="flex flex-col justify-center p-6 sm:p-8 lg:col-span-5">
            <div className="mb-5">
              <div className="mb-3 flex items-center justify-between lg:hidden">
                <div className="flex items-center gap-2">
                  <ArkaLogoMark />
                  <span className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                    Arka
                  </span>
                </div>
                {versionLabel && (
                  <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {versionLabel}
                  </span>
                )}
              </div>
              <h1
                className="text-[18px] font-semibold tracking-[-0.02em]"
                style={{ color: 'var(--text-primary)' }}
              >
                {t('login.cardTitle')}
              </h1>
              <p className="mt-1 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
                {t('login.localLdapHint')}
              </p>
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
              <div className="mt-5 space-y-2.5">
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

            {/* Mobile Public Portal link */}
            <div
              className="mt-5 border-t pt-4 text-center lg:hidden"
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
        </div>
      </div>
    </div>
  );
}

function ArkaLogoMark({ size = 'sm' }: { size?: 'sm' | 'md' }) {
  const dim = size === 'md' ? 'h-8 w-8' : 'h-7 w-7';
  const svgDim = size === 'md' ? 'h-4.5 w-4.5' : 'h-4 w-4';
  return (
    <span
      className={`flex shrink-0 items-center justify-center rounded-md text-white ${dim}`}
      style={{ backgroundColor: 'var(--accent-btn)' }}
    >
      <svg viewBox="0 0 24 24" className={svgDim} fill="none" stroke="currentColor" strokeWidth="2.2">
        <path d="M12 2L3 7v10l9 5 9-5V7l-9-5z" strokeLinejoin="round" />
        <path d="M12 22V12M3 7l9 5 9-5" strokeLinejoin="round" />
      </svg>
    </span>
  );
}
