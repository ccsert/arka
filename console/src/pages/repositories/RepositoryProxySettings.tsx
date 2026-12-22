import { repositorySection } from './RepositoryPanel';
import { useEffect, useState } from 'react';
import { Check, Gauge, Globe, Info, Lock, Zap } from 'lucide-react';
import { ProxyGovernanceSection } from '../../components/ProxyGovernanceSection';
import { Button } from '../../components/ui/Button';
import { CredentialStatusBadge } from '../../components/ui/CredentialStatusBadge';
import { TextInput } from '../../components/ui/Input';
import { NumberInput } from '../../components/ui/NumberInput';
import { AppSwitch } from '../../components/ui/Switch';
import { useI18n } from '../../lib/i18n';
import { buildUpdateUpstreamPayload } from '../../lib/m1Payloads';
import { buildStreamingDownloadPatch } from '../../lib/m4Payloads';
import type { Repository } from '../../client/types.gen';

import type { useRepositorySettingsMutation } from './useRepositorySettingsMutation';

export function useRepositoryProxySettings(upstream: Repository['upstream']) {
  const [proxyUpstreamUrl, setProxyUpstreamUrl] = useState('');
  const [proxyOriginUser, setProxyOriginUser] = useState('');
  const [proxyOriginPass, setProxyOriginPass] = useState('');
  const [proxyOriginToken, setProxyOriginToken] = useState('');
  const [proxyOutboundUrl, setProxyOutboundUrl] = useState('');
  const [proxyOutboundUser, setProxyOutboundUser] = useState('');
  const [proxyOutboundPass, setProxyOutboundPass] = useState('');
  const [clearProxyAuth, setClearProxyAuth] = useState(false);
  const [proxyCacheTtl, setProxyCacheTtl] = useState(3600);
  const [proxyMetaTtl, setProxyMetaTtl] = useState(300);
  const [proxyNegTtl, setProxyNegTtl] = useState(0);
  const [proxyPersist, setProxyPersist] = useState(true);
  const [proxySaved, setProxySaved] = useState(false);
  const [streamingSaved, setStreamingSaved] = useState(false);

  useEffect(() => {
    const up = upstream;
    if (up) {
      setProxyUpstreamUrl(up.url);
      setProxyOriginUser(up.username ?? '');
      setProxyOriginPass('');
      setProxyOriginToken('');
      setProxyOutboundUrl(up.proxyUrl ?? '');
      setProxyOutboundUser(up.proxyUsername ?? '');
      setProxyOutboundPass('');
      setClearProxyAuth(false);
      setProxyCacheTtl(up.cacheTtlSeconds ?? 3600);
      setProxyMetaTtl(up.metadataCacheTtlSeconds ?? 300);
      setProxyNegTtl(up.negativeCacheTtlSeconds ?? 0);
      setProxyPersist(Boolean(up.pullThroughPersist));
    }
  }, [upstream]);

  return {
    proxyUpstreamUrl, setProxyUpstreamUrl, proxyOriginUser, setProxyOriginUser,
    proxyOriginPass, setProxyOriginPass, proxyOriginToken, setProxyOriginToken,
    proxyOutboundUrl, setProxyOutboundUrl, proxyOutboundUser, setProxyOutboundUser,
    proxyOutboundPass, setProxyOutboundPass, clearProxyAuth, setClearProxyAuth,
    proxyCacheTtl, setProxyCacheTtl, proxyMetaTtl, setProxyMetaTtl, proxyNegTtl, setProxyNegTtl,
    proxyPersist, setProxyPersist, proxySaved, setProxySaved, streamingSaved, setStreamingSaved,
  };
}

export function RepositoryProxySettings({ repo, canManageRouting, model, updateSettingsMut }: {
  repo: Repository;
  canManageRouting: boolean;
  model: ReturnType<typeof useRepositoryProxySettings>;
  updateSettingsMut: ReturnType<typeof useRepositorySettingsMutation>;
}) {
  const { t } = useI18n();
  const {
    proxyUpstreamUrl, setProxyUpstreamUrl, proxyOriginUser, setProxyOriginUser,
    proxyOriginPass, setProxyOriginPass, proxyOriginToken, setProxyOriginToken,
    proxyOutboundUrl, setProxyOutboundUrl, proxyOutboundUser, setProxyOutboundUser,
    proxyOutboundPass, setProxyOutboundPass, clearProxyAuth, setClearProxyAuth,
    proxyCacheTtl, setProxyCacheTtl, proxyMetaTtl, setProxyMetaTtl, proxyNegTtl, setProxyNegTtl,
    proxyPersist, setProxyPersist, proxySaved, setProxySaved, streamingSaved, setStreamingSaved,
  } = model;
  return (
    <>
      {/* Proxy Progressive Streaming Download (Single-Field Dirty PATCH) */}
      {repo.type === 'proxy' && repo.upstream && (
        <section
          className={repositorySection}
          style={{ borderColor: 'var(--border-subtle)' }}
          data-testid="proxy-streaming-section"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              <Zap className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
              <span>{t('proxyStream.title')}</span>
            </div>
            {streamingSaved && (
              <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                <Check className="h-3.5 w-3.5" />
                {t('proxyStream.saved')}
              </span>
            )}
          </div>

          <div
            className="rounded-lg border px-3.5 py-3"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
          >
            <AppSwitch
              checked={Boolean(repo.upstream.streamingDownloadEnabled)}
              disabled={updateSettingsMut.isPending}
              onCheckedChange={(checked) => {
                const patch = buildStreamingDownloadPatch(
                  Boolean(repo.upstream?.streamingDownloadEnabled),
                  checked,
                );
                if (!patch) return;
                setStreamingSaved(false);
                updateSettingsMut.mutate(patch, {
                  onSuccess: () => {
                    setStreamingSaved(true);
                    setTimeout(() => setStreamingSaved(false), 2500);
                  },
                });
              }}
              label={t('proxyStream.label')}
              description={t('proxyStream.hint')}
            />
          </div>

          <div
            className="flex items-start gap-2 rounded-md border px-3 py-2 text-[11px] leading-relaxed"
            style={{
              backgroundColor: 'var(--status-info-bg)',
              borderColor: 'var(--status-info-border)',
              color: 'var(--status-info-text)',
            }}
          >
            <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>{t('proxyStream.bufferedGuardNote')}</span>
          </div>
        </section>
      )}

      {/* Proxy Governance & Anti-Poisoning Policy */}
      {repo.type === 'proxy' && (
        <ProxyGovernanceSection repo={repo} canManageRouting={canManageRouting} />
      )}

      {/* Proxy Cache Policy & Split TTL */}
      {repo.type === 'proxy' && repo.upstream && (
        <section className={repositorySection} style={{ borderColor: 'var(--border-subtle)' }}>
          <div>
            <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              <Gauge className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
              {t('repoDetail.proxyCacheTitle')}
            </div>
            <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('repoDetail.proxyCacheHint')}
            </p>
          </div>

          <form
            onSubmit={(e) => {
              e.preventDefault();
              setProxySaved(false);
              updateSettingsMut.mutate(
                {
                  upstream: buildUpdateUpstreamPayload(repo.upstream, {
                    url: proxyUpstreamUrl,
                    username: proxyOriginUser,
                    password: proxyOriginPass,
                    bearerToken: proxyOriginToken,
                    proxyUrl: proxyOutboundUrl,
                    proxyUsername: proxyOutboundUser,
                    proxyPassword: proxyOutboundPass,
                    clearProxyAuth,
                    cacheTtlSeconds: proxyCacheTtl,
                    metadataCacheTtlSeconds: proxyMetaTtl,
                    negativeCacheTtlSeconds: proxyNegTtl,
                    pullThroughPersist: proxyPersist,
                  }),
                },
                {
                  onSuccess: () => {
                    setProxyOriginPass('');
                    setProxyOriginToken('');
                    setProxyOutboundPass('');
                    setClearProxyAuth(false);
                    setProxySaved(true);
                    setTimeout(() => setProxySaved(false), 2500);
                  },
                },
              );
            }}
            className="space-y-4"
          >
            <TextInput
              label={t('repoDetail.proxyUpstreamUrl')}
              type="url"
              value={proxyUpstreamUrl}
              onChange={setProxyUpstreamUrl}
              required
              leftIcon={<Globe className="h-3.5 w-3.5" />}
            />

            {/* Origin Authentication Credentials */}
            <div
              className="space-y-3 rounded-lg border p-3.5"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                  {t('repoDetail.originAuthTitle')}
                </span>
                <div className="flex flex-wrap items-center gap-1.5">
                  {repo.upstream.hasPassword && (
                    <CredentialStatusBadge
                      configured
                      label={t('cred.passwordEncrypted')}
                      size="xs"
                    />
                  )}
                  {repo.upstream.hasBearerToken && (
                    <CredentialStatusBadge
                      configured
                      label={t('cred.bearerTokenEncrypted')}
                      size="xs"
                    />
                  )}
                  {!repo.upstream.hasPassword && !repo.upstream.hasBearerToken && (
                    <CredentialStatusBadge
                      configured={false}
                      unconfiguredLabel={t('cred.noAuthConfigured')}
                      size="xs"
                    />
                  )}
                </div>
              </div>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <TextInput
                  label={t('repoDetail.originUser')}
                  value={proxyOriginUser}
                  onChange={setProxyOriginUser}
                  placeholder="upstream-user"
                />
                <TextInput
                  label={t('repoDetail.originPass')}
                  labelExtra={
                    <CredentialStatusBadge
                      configured={repo.upstream.hasPassword}
                      size="xs"
                    />
                  }
                  type="password"
                  value={proxyOriginPass}
                  onChange={setProxyOriginPass}
                  placeholder="••••••••"
                  hint={repo.upstream.hasPassword ? t('repoDetail.secretKeepBlankHint') : undefined}
                  leftIcon={<Lock className="h-3.5 w-3.5" />}
                />
              </div>
              <TextInput
                label={t('repoDetail.originBearerToken')}
                labelExtra={
                  <CredentialStatusBadge
                    configured={repo.upstream.hasBearerToken}
                    size="xs"
                  />
                }
                type="password"
                value={proxyOriginToken}
                onChange={setProxyOriginToken}
                placeholder="••••••••"
                hint={repo.upstream.hasBearerToken ? t('repoDetail.secretKeepBlankHint') : undefined}
                leftIcon={<Lock className="h-3.5 w-3.5" />}
              />
            </div>

            {/* Outbound Proxy Settings & Auth */}
            <div
              className="space-y-3 rounded-lg border p-3.5"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
                  {t('repos.fieldOutboundProxy')}
                </span>
                <CredentialStatusBadge
                  configured={repo.upstream.hasProxyPassword}
                  label={t('cred.proxyPasswordEncrypted')}
                  unconfiguredLabel={t('cred.unconfigured')}
                  size="xs"
                />
              </div>
              <TextInput
                value={proxyOutboundUrl}
                onChange={setProxyOutboundUrl}
                placeholder="http://proxy.corp:8080 or socks5h://127.0.0.1:1080"
              />
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <TextInput
                  label={t('repos.fieldProxyUser')}
                  value={proxyOutboundUser}
                  onChange={setProxyOutboundUser}
                  disabled={clearProxyAuth}
                  placeholder="proxy-user"
                />
                <TextInput
                  label={t('repos.fieldProxyPass')}
                  labelExtra={
                    <CredentialStatusBadge
                      configured={repo.upstream.hasProxyPassword}
                      size="xs"
                    />
                  }
                  type="password"
                  value={proxyOutboundPass}
                  onChange={setProxyOutboundPass}
                  disabled={clearProxyAuth}
                  placeholder="••••••••"
                  hint={repo.upstream.hasProxyPassword ? t('repoDetail.secretKeepBlankHint') : undefined}
                  leftIcon={<Lock className="h-3.5 w-3.5" />}
                />
              </div>
              {(repo.upstream.hasProxyPassword || repo.upstream.proxyUsername) && (
                <AppSwitch
                  checked={clearProxyAuth}
                  onCheckedChange={(checked) => {
                    setClearProxyAuth(checked);
                    if (checked) setProxyOutboundPass('');
                  }}
                  label={t('repoDetail.clearProxyAuth')}
                  description={t('repoDetail.clearProxyAuthHint')}
                />
              )}
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <NumberInput
                label={t('repos.fieldCacheTtl')}
                value={proxyCacheTtl}
                onChange={setProxyCacheTtl}
                min={0}
                max={2592000}
                step={300}
                unit="s"
              />
              <NumberInput
                label={t('repos.fieldMetaTtl')}
                value={proxyMetaTtl}
                onChange={setProxyMetaTtl}
                min={0}
                max={86400}
                step={60}
                unit="s"
              />
              <NumberInput
                label={t('repos.fieldNegTtl')}
                value={proxyNegTtl}
                onChange={setProxyNegTtl}
                min={0}
                max={3600}
                step={15}
                unit="s"
              />
            </div>

            <AppSwitch
              checked={proxyPersist}
              onCheckedChange={setProxyPersist}
              label={t('repoDetail.pullThroughPersist')}
              description={t('repoDetail.pullThroughHint')}
            />

            <div className="flex items-center gap-3">
              <Button type="submit" variant="primary" disabled={updateSettingsMut.isPending}>
                {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
              </Button>
              {proxySaved && (
                <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                  <Check className="h-3.5 w-3.5" />
                  {t('repoDetail.proxySaved')}
                </span>
              )}
            </div>
          </form>
        </section>
      )}
    </>
  );
}
