import { useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  Building2,
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  ExternalLink,
  Globe,
  HardDrive,
  Key,
  KeyRound,
  ListChecks,
  Pencil,
  Plug,
  RefreshCw,
  RotateCcw,
  Server,
  Trash2,
  X,
} from 'lucide-react';
import {
  createWebhook,
  deleteLdapProvider,
  deleteOidcProvider,
  deleteSigningKey,
  deleteWebhook,
  generateSigningKey,
  getObservabilityStatus,
  getReadiness,
  listLdapProviders,
  listOidcProviders,
  listRepositories,
  listSigningKeys,
  listWebhookDeliveries,
  listWebhooks,
  replayWebhookDelivery,
  runBlobGc,
  testLdapProvider,
  upsertLdapProvider,
  upsertOidcProvider,
} from '../client/sdk.gen';
import type { LdapProvider, Repository } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

function parseCommaList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export function PlatformPage() {
  const { t } = useI18n();
  const qc = useQueryClient();

  const [gcLimit, setGcLimit] = useState(500);
  const [whName, setWhName] = useState('');
  const [whUrl, setWhUrl] = useState('');
  const [whSecret, setWhSecret] = useState('');
  const [selectedWhId, setSelectedWhId] = useState('');

  const [oidcName, setOidcName] = useState('');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcRedirect, setOidcRedirect] = useState('http://localhost:8080/auth/oidc/callback');
  const [oidcDefaultRole, setOidcDefaultRole] = useState<'member' | 'admin'>('member');

  const [editingLdapId, setEditingLdapId] = useState('');
  const [ldapName, setLdapName] = useState('');
  const [ldapUrl, setLdapUrl] = useState('');
  const [ldapUserBaseDn, setLdapUserBaseDn] = useState('');
  const [ldapBindDn, setLdapBindDn] = useState('');
  const [ldapBindPassword, setLdapBindPassword] = useState('');
  const [ldapUserFilter, setLdapUserFilter] = useState('(|(uid=%s)(sAMAccountName=%s)(mail=%s))');
  const [ldapUsernameAttr, setLdapUsernameAttr] = useState('uid');
  const [ldapDisplayNameAttr, setLdapDisplayNameAttr] = useState('cn');
  const [ldapEmailAttr, setLdapEmailAttr] = useState('mail');
  const [ldapGroupBaseDn, setLdapGroupBaseDn] = useState('');
  const [ldapGroupFilter, setLdapGroupFilter] = useState('(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
  const [ldapGroupNameAttr, setLdapGroupNameAttr] = useState('cn');
  const [ldapAdminGroups, setLdapAdminGroups] = useState('');
  const [ldapDefaultRole, setLdapDefaultRole] = useState<'member' | 'admin'>('member');
  const [ldapStartTls, setLdapStartTls] = useState(false);
  const [ldapInsecureTls, setLdapInsecureTls] = useState(false);
  const [ldapEnabled, setLdapEnabled] = useState(true);
  const [showLdapAdvanced, setShowLdapAdvanced] = useState(false);
  const [ldapTestResults, setLdapTestResults] = useState<
    Record<string, { ok: boolean; latencyMs?: number; error?: string }>
  >({});
  const [testingLdapId, setTestingLdapId] = useState('');

  const [keyName, setKeyName] = useState('');
  const [keyAlgo, setKeyAlgo] = useState<'rsa-2048' | 'rsa-4096' | 'ecdsa-p256'>('rsa-2048');
  const [keyRepoId, setKeyRepoId] = useState('__default__');
  const [copiedKeyId, setCopiedKeyId] = useState('');

  const readinessQuery = useQuery({
    queryKey: ['system', 'readiness'],
    queryFn: async () => unwrap(await getReadiness()),
  });

  const obsQuery = useQuery({
    queryKey: ['observability', 'status'],
    queryFn: async () => unwrap(await getObservabilityStatus()),
  });

  const webhooksQuery = useQuery({
    queryKey: ['webhooks'],
    queryFn: async () => unwrap(await listWebhooks()),
  });

  const deliveriesQuery = useQuery({
    queryKey: ['webhooks', selectedWhId, 'deliveries'],
    enabled: Boolean(selectedWhId),
    queryFn: async () => unwrap(await listWebhookDeliveries({ path: { id: selectedWhId } })),
  });

  const oidcQuery = useQuery({
    queryKey: ['oidc', 'providers'],
    queryFn: async () => unwrap(await listOidcProviders()),
  });

  const ldapQuery = useQuery({
    queryKey: ['ldap', 'providers'],
    queryFn: async () => unwrap(await listLdapProviders()),
  });

  const signingKeysQuery = useQuery({
    queryKey: ['security', 'signing-keys'],
    queryFn: async () => unwrap(await listSigningKeys()),
  });

  const reposQuery = useQuery({
    queryKey: ['repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const createWhMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createWebhook({
          body: { name: whName, url: whUrl, secret: whSecret, events: ['*'] },
        }),
      ),
    onSuccess: (wh) => {
      setWhName('');
      setWhUrl('');
      setWhSecret('');
      setSelectedWhId(wh.id);
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
  });

  const deleteWhMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteWebhook({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['webhooks'] }),
  });

  const replayMut = useMutation({
    mutationFn: async (id: string) => unwrap(await replayWebhookDelivery({ path: { id } })),
    onSuccess: () =>
      void qc.invalidateQueries({ queryKey: ['webhooks', selectedWhId, 'deliveries'] }),
  });

  const gcMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runBlobGc({ body: { dryRun, limit: gcLimit } })),
  });

  const createOidcMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertOidcProvider({
          body: {
            name: oidcName,
            issuerUrl: oidcIssuer,
            clientId: oidcClientId,
            redirectUrl: oidcRedirect,
            defaultRole: oidcDefaultRole,
          },
        }),
      ),
    onSuccess: () => {
      setOidcName('');
      setOidcIssuer('');
      setOidcClientId('');
      void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] });
    },
  });

  const deleteOidcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteOidcProvider({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] }),
  });

  const resetLdapForm = () => {
    setEditingLdapId('');
    setLdapName('');
    setLdapUrl('');
    setLdapUserBaseDn('');
    setLdapBindDn('');
    setLdapBindPassword('');
    setLdapUserFilter('(|(uid=%s)(sAMAccountName=%s)(mail=%s))');
    setLdapUsernameAttr('uid');
    setLdapDisplayNameAttr('cn');
    setLdapEmailAttr('mail');
    setLdapGroupBaseDn('');
    setLdapGroupFilter('(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
    setLdapGroupNameAttr('cn');
    setLdapAdminGroups('');
    setLdapDefaultRole('member');
    setLdapStartTls(false);
    setLdapInsecureTls(false);
    setLdapEnabled(true);
  };

  const upsertLdapMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertLdapProvider({
          body: {
            name: ldapName.trim(),
            url: ldapUrl.trim(),
            startTls: ldapStartTls,
            insecureSkipVerify: ldapInsecureTls,
            bindDn: ldapBindDn.trim(),
            bindPassword: ldapBindPassword,
            userBaseDn: ldapUserBaseDn.trim(),
            userFilter: ldapUserFilter.trim(),
            usernameAttr: ldapUsernameAttr.trim(),
            displayNameAttr: ldapDisplayNameAttr.trim(),
            emailAttr: ldapEmailAttr.trim(),
            groupBaseDn: ldapGroupBaseDn.trim(),
            groupFilter: ldapGroupFilter.trim(),
            groupNameAttr: ldapGroupNameAttr.trim(),
            defaultRole: ldapDefaultRole,
            adminGroups: parseCommaList(ldapAdminGroups),
            enabled: ldapEnabled,
          },
        }),
      ),
    onSuccess: () => {
      resetLdapForm();
      void qc.invalidateQueries({ queryKey: ['ldap', 'providers'] });
    },
  });

  const deleteLdapMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteLdapProvider({ path: { id } })),
    onSuccess: (_, id) => {
      if (editingLdapId === id) resetLdapForm();
      void qc.invalidateQueries({ queryKey: ['ldap', 'providers'] });
    },
  });

  const testLdapMut = useMutation({
    mutationFn: async (id: string) => {
      setTestingLdapId(id);
      return unwrap(await testLdapProvider({ path: { id } }));
    },
    onSuccess: (res, id) => {
      setLdapTestResults((prev) => ({
        ...prev,
        [id]: { ok: res.success, latencyMs: res.latencyMs },
      }));
    },
    onError: (err, id) => {
      setLdapTestResults((prev) => ({
        ...prev,
        [id]: { ok: false, error: err.message },
      }));
    },
    onSettled: () => setTestingLdapId(''),
  });

  const handleEditLdap = (p: LdapProvider) => {
    setEditingLdapId(p.id);
    setLdapName(p.name);
    setLdapUrl(p.url);
    setLdapUserBaseDn(p.userBaseDn);
    setLdapBindDn(p.bindDn);
    setLdapBindPassword('');
    setLdapUserFilter(p.userFilter || '(|(uid=%s)(sAMAccountName=%s)(mail=%s))');
    setLdapUsernameAttr(p.usernameAttr || 'uid');
    setLdapDisplayNameAttr(p.displayNameAttr || 'cn');
    setLdapEmailAttr(p.emailAttr || 'mail');
    setLdapGroupBaseDn(p.groupBaseDn);
    setLdapGroupFilter(p.groupFilter || '(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
    setLdapGroupNameAttr(p.groupNameAttr || 'cn');
    setLdapAdminGroups((p.adminGroups ?? []).join(', '));
    setLdapDefaultRole(p.defaultRole);
    setLdapStartTls(p.startTls);
    setLdapInsecureTls(p.insecureSkipVerify);
    setLdapEnabled(p.enabled);
  };

  const handleSaveLdap = (e: FormEvent) => {
    e.preventDefault();
    upsertLdapMut.mutate();
  };

  const generateKeyMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await generateSigningKey({
          body: {
            name: keyName.trim(),
            algorithm: keyAlgo,
            ...(keyRepoId && keyRepoId !== '__default__' ? { repoId: keyRepoId } : {}),
          },
        }),
      ),
    onSuccess: () => {
      setKeyName('');
      setKeyRepoId('__default__');
      void qc.invalidateQueries({ queryKey: ['security', 'signing-keys'] });
    },
  });

  const deleteKeyMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteSigningKey({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['security', 'signing-keys'] }),
  });

  const repoById = new Map<string, Repository>();
  for (const r of reposQuery.data?.items ?? []) {
    repoById.set(r.id, r);
  }

  const handleCreateWh = (e: FormEvent) => {
    e.preventDefault();
    createWhMut.mutate();
  };

  const handleCreateOidc = (e: FormEvent) => {
    e.preventDefault();
    createOidcMut.mutate();
  };

  const obs = obsQuery.data;
  const proxyTotal =
    (obs?.proxyCacheHits ?? 0) +
    (obs?.proxyCacheMisses ?? 0) +
    (obs?.proxyRevalidated ?? 0) +
    (obs?.proxyNegativeHits ?? 0);
  const proxyHitPct =
    proxyTotal > 0
      ? Math.round(
          (((obs?.proxyCacheHits ?? 0) + (obs?.proxyRevalidated ?? 0) + (obs?.proxyNegativeHits ?? 0)) / proxyTotal) *
            100,
        )
      : 0;

  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('platform.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('platform.subtitle')}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <Link
            to="/storage-pools"
            className="inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
          >
            <HardDrive className="h-3.5 w-3.5" />
            {t('platform.openPools')}
          </Link>
          <Link
            to="/jobs"
            className="inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
          >
            <ListChecks className="h-3.5 w-3.5" />
            {t('platform.openJobs')}
          </Link>
        </div>
      </div>

      {/* Cluster Readiness Probe (/api/v1/ready) */}
      <section
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-2.5 text-xs"
        style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
      >
        <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5">
          <span className="inline-flex items-center gap-1.5 font-medium" style={{ color: 'var(--text-primary)' }}>
            <Server className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
            {t('platform.readinessTitle')}
          </span>
          {readinessQuery.data && (
            <>
              <span className="inline-flex items-center gap-1.5 font-medium">
                <span
                  className="h-1.5 w-1.5 rounded-full"
                  style={{
                    backgroundColor: readinessQuery.data.status === 'ready' ? '#10b981' : '#f43f5e',
                  }}
                />
                <span style={{ color: 'var(--text-primary)' }}>
                  {readinessQuery.data.status === 'ready'
                    ? t('platform.readinessReady')
                    : t('platform.readinessNotReady')}
                </span>
              </span>
              <span style={{ color: 'var(--text-muted)' }}>
                {t('platform.readinessReplica')}:{' '}
                <span className="font-mono" style={{ color: 'var(--text-secondary)' }}>
                  {readinessQuery.data.replicaId}
                </span>
              </span>
              {(readinessQuery.data.checks ?? []).map((chk) => (
                <span key={chk.name} className="inline-flex items-center gap-1.5 font-mono text-[11px]">
                  <span
                    className="h-1.5 w-1.5 rounded-full"
                    style={{ backgroundColor: chk.status === 'ok' ? '#10b981' : '#f43f5e' }}
                  />
                  <span style={{ color: 'var(--text-secondary)' }}>{chk.name}</span>
                  <span style={{ color: 'var(--text-muted)' }}>{chk.latencyMs}ms</span>
                </span>
              ))}
            </>
          )}
        </div>
        <Button
          size="sm"
          variant="ghost"
          disabled={readinessQuery.isFetching}
          onClick={() => void readinessQuery.refetch()}
        >
          <RefreshCw className={`h-3 w-3 ${readinessQuery.isFetching ? 'animate-spin' : ''}`} />
        </Button>
      </section>

      {/* Observability & Data-Plane Acceleration */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-3"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <div>
            <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              <Activity className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
              {t('platform.obsTitle')}
            </div>
            <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('platform.obsHint')}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            {obs?.metricsEnabled && obs.metricsPath && (
              <a
                href={obs.metricsPath}
                target="_blank"
                rel="noreferrer"
                className="inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
              >
                {t('platform.obsOpenMetrics')}
                <ExternalLink className="h-3 w-3" />
              </a>
            )}
            <Button
              size="sm"
              variant="secondary"
              disabled={obsQuery.isFetching}
              onClick={() => void obsQuery.refetch()}
            >
              <RefreshCw className={`h-3 w-3 ${obsQuery.isFetching ? 'animate-spin' : ''}`} />
              {t('common.refresh')}
            </Button>
          </div>
        </div>

        {/* Capability status bar */}
        <div
          className="flex flex-wrap items-center gap-x-6 gap-y-2 border-b px-6 py-2.5 text-xs"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <StatusPill label={t('platform.obsMetrics')} enabled={Boolean(obs?.metricsEnabled)} detail={obs?.metricsPath || undefined} />
          <StatusPill
            label={t('platform.obsPresign')}
            enabled={Boolean(obs?.presignRedirectEnabled)}
            detail={
              obs?.presignRedirectEnabled
                ? t('platform.obsPresignSub', {
                    ttl: obs.presignTtlSeconds,
                    min: formatBytes(obs.presignMinBytes),
                  })
                : undefined
            }
          />
          <StatusPill label={t('platform.obsTracing')} enabled={Boolean(obs?.tracingEnabled)} />
        </div>

        {/* Hairline telemetry strip */}
        <div
          className="grid grid-cols-2 divide-y sm:grid-cols-5 sm:divide-x sm:divide-y-0"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <ObsMetricCell label={t('platform.obsHttpReqs')} value={String(obs?.httpRequestsTotal ?? 0)} />
          <ObsMetricCell
            label={t('platform.obsCacheHitRate')}
            value={proxyTotal > 0 ? `${proxyHitPct}%` : '—'}
            sub={t('platform.obsCacheSub', {
              hits: obs?.proxyCacheHits ?? 0,
              reval: obs?.proxyRevalidated ?? 0,
              neg: obs?.proxyNegativeHits ?? 0,
            })}
          />
          <ObsMetricCell label={t('platform.obsPresignCount')} value={String(obs?.presignRedirects ?? 0)} />
          <ObsMetricCell
            label={t('platform.obsRangeNotMod')}
            value={`${obs?.rangeRequests ?? 0} / ${obs?.notModifiedCount ?? 0}`}
          />
          <ObsMetricCell label={t('platform.obsBlobErrors')} value={String(obs?.blobStoreErrors ?? 0)} />
        </div>
      </section>

      {/* Blob GC */}
      <section className="border-b px-6 py-5 space-y-3" style={{ borderColor: 'var(--border-subtle)' }}>
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div>
            <div className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              {t('platform.gcTitle')}
            </div>
            <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
              {t('platform.gcHint')}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <NumberInput
              value={gcLimit}
              onChange={setGcLimit}
              min={10}
              max={5000}
              step={50}
              unit="blobs"
              className="w-36"
            />
            <Button variant="secondary" disabled={gcMut.isPending} onClick={() => gcMut.mutate(true)}>
              {t('platform.gcDryRun')}
            </Button>
            <Button variant="primary" disabled={gcMut.isPending} onClick={() => gcMut.mutate(false)}>
              {t('platform.gcRun')}
            </Button>
          </div>
        </div>
        {gcMut.data && (
          <div
            className="rounded-md border px-3 py-2 text-xs"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-primary)',
            }}
          >
            {gcMut.data.dryRun ? 'Dry-Run' : 'Completed'}: <b>{gcMut.data.orphanedBlobs}</b> orphaned,{' '}
            <b>{gcMut.data.deletedBlobs}</b> deleted ({formatBytes(gcMut.data.reclaimedBytes)}).
          </div>
        )}
      </section>

      {/* Webhooks */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('platform.whTitle')}
        </div>

        <form
          onSubmit={handleCreateWh}
          className="grid grid-cols-1 gap-2.5 border-b px-6 py-4 md:grid-cols-12"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <TextInput value={whName} onChange={setWhName} required placeholder="ci-notifier" className="md:col-span-3" />
          <TextInput
            type="url"
            value={whUrl}
            onChange={setWhUrl}
            required
            placeholder="https://hooks.internal/arka"
            leftIcon={<Globe className="h-3.5 w-3.5" />}
            className="md:col-span-4"
          />
          <TextInput
            type="password"
            value={whSecret}
            onChange={setWhSecret}
            placeholder="HMAC secret"
            leftIcon={<Key className="h-3.5 w-3.5" />}
            className="md:col-span-3"
          />
          <div className="md:col-span-2">
            <Button type="submit" variant="primary" className="w-full">
              {t('platform.whAdd')}
            </Button>
          </div>
        </form>

        <table className="w-full text-left text-xs">
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(webhooksQuery.data?.items ?? []).map((wh) => (
              <tr key={wh.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                  {wh.name}
                </td>
                <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                  {wh.url}
                </td>
                <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-secondary)' }}>
                  {(wh.events ?? []).join(', ')}
                </td>
                <td className="px-6 py-2.5 text-right space-x-1.5">
                  <Button size="sm" variant="secondary" onClick={() => setSelectedWhId(wh.id)}>
                    {t('platform.whDeliveries')}
                  </Button>
                  <button
                    type="button"
                    onClick={() => deleteWhMut.mutate(wh.id)}
                    className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <Trash2 className="inline h-3.5 w-3.5" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>

        {selectedWhId && (
          <div className="border-t" style={{ borderColor: 'var(--border-subtle)' }}>
            <table className="w-full text-left text-xs">
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {(deliveriesQuery.data?.items ?? []).map((d) => (
                  <tr key={d.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2 font-mono" style={{ color: 'var(--text-primary)' }}>
                      {d.eventAction}
                    </td>
                    <td className="px-4 py-2 font-medium">
                      <span className={d.success ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-500'}>
                        HTTP {d.statusCode}
                      </span>
                    </td>
                    <td className="tabular-nums px-4 py-2" style={{ color: 'var(--text-muted)' }}>
                      {d.durationMs} ms
                    </td>
                    <td className="tabular-nums px-4 py-2" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(d.createdAt)}
                    </td>
                    <td className="px-6 py-2 text-right">
                      <Button size="sm" variant="secondary" onClick={() => replayMut.mutate(d.id)}>
                        <RotateCcw className="h-3 w-3" /> {t('platform.whReplay')}
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* OIDC */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('platform.oidcTitle')}
        </div>

        <form
          onSubmit={handleCreateOidc}
          className="grid grid-cols-1 gap-2.5 border-b px-6 py-4 md:grid-cols-12"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <TextInput value={oidcName} onChange={setOidcName} required placeholder="corp-sso" className="md:col-span-2" />
          <TextInput
            type="url"
            value={oidcIssuer}
            onChange={setOidcIssuer}
            required
            placeholder="https://idp.company.com"
            className="md:col-span-3"
          />
          <TextInput
            value={oidcClientId}
            onChange={setOidcClientId}
            required
            placeholder="arka-client-id"
            className="md:col-span-2"
          />
          <TextInput type="url" value={oidcRedirect} onChange={setOidcRedirect} required className="md:col-span-2" />
          <AppSelect
            value={oidcDefaultRole}
            onValueChange={(v) => {
              if (v === 'member' || v === 'admin') setOidcDefaultRole(v);
            }}
            options={[
              { value: 'member', label: 'Member' },
              { value: 'admin', label: 'Admin' },
            ]}
            className="md:col-span-1"
          />
          <div className="md:col-span-2">
            <Button type="submit" variant="primary" className="w-full">
              {t('platform.oidcSave')}
            </Button>
          </div>
        </form>

        <table className="w-full text-left text-xs">
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(oidcQuery.data?.items ?? []).map((p) => (
              <tr key={p.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                  {p.name}
                </td>
                <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                  {p.issuerUrl}
                </td>
                <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-secondary)' }}>
                  {p.clientId}
                </td>
                <td className="px-4 py-2.5 uppercase" style={{ color: 'var(--text-secondary)' }}>
                  {p.defaultRole}
                </td>
                <td className="px-6 py-2.5 text-right">
                  <button
                    type="button"
                    onClick={() => deleteOidcMut.mutate(p.id)}
                    className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                    style={{ color: 'var(--text-muted)' }}
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>

      {/* LDAP / Active Directory */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <span className="inline-flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            <Building2 className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
            {t('platform.ldapTitle')}
          </span>
          {editingLdapId && (
            <Button size="sm" variant="ghost" onClick={resetLdapForm}>
              <X className="h-3 w-3" />
              {t('common.cancel')}
            </Button>
          )}
        </div>

        <form
          onSubmit={handleSaveLdap}
          className="space-y-3 border-b px-6 py-4"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('platform.ldapHint')}
          </p>

          <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
            <TextInput
              label={t('platform.ldapName')}
              value={ldapName}
              onChange={setLdapName}
              required
              placeholder="corp-ad"
              className="md:col-span-2"
            />
            <TextInput
              label={t('platform.ldapUrl')}
              value={ldapUrl}
              onChange={setLdapUrl}
              required
              placeholder="ldaps://ad.company.com:636"
              className="md:col-span-4"
            />
            <TextInput
              label={t('platform.ldapUserBaseDn')}
              value={ldapUserBaseDn}
              onChange={setLdapUserBaseDn}
              required
              placeholder="ou=users,dc=corp,dc=local"
              className="md:col-span-4"
            />
            <AppSelect
              label={t('platform.ldapDefaultRole')}
              value={ldapDefaultRole}
              onValueChange={(v) => {
                if (v === 'member' || v === 'admin') setLdapDefaultRole(v);
              }}
              options={[
                { value: 'member', label: 'Member' },
                { value: 'admin', label: 'Admin' },
              ]}
              className="md:col-span-2"
            />
          </div>

          <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
            <TextInput
              label={t('platform.ldapBindDn')}
              value={ldapBindDn}
              onChange={setLdapBindDn}
              placeholder="cn=svc-arka,ou=service,dc=corp,dc=local"
              className="md:col-span-3"
            />
            <TextInput
              label={t('platform.ldapBindPassword')}
              type="password"
              value={ldapBindPassword}
              onChange={setLdapBindPassword}
              placeholder={editingLdapId ? t('platform.ldapPasswordKeepHint') : '••••••••'}
              leftIcon={<Key className="h-3.5 w-3.5" />}
              className="md:col-span-3"
            />
            <TextInput
              label={t('platform.ldapAdminGroups')}
              value={ldapAdminGroups}
              onChange={setLdapAdminGroups}
              placeholder="cn=arka-admins,ou=groups,dc=corp,dc=local"
              className="md:col-span-4"
            />
            <div className="md:col-span-2">
              <Button
                type="submit"
                variant="primary"
                disabled={upsertLdapMut.isPending}
                className="w-full"
              >
                {upsertLdapMut.isPending
                  ? t('common.saving')
                  : editingLdapId
                    ? t('platform.ldapUpdate')
                    : t('platform.ldapSave')}
              </Button>
            </div>
          </div>

          <div className="flex flex-wrap items-center justify-between gap-4 pt-1">
            <div className="flex flex-wrap items-center gap-5">
              <AppSwitch checked={ldapEnabled} onCheckedChange={setLdapEnabled} label={t('platform.ldapEnabled')} />
              <AppSwitch checked={ldapStartTls} onCheckedChange={setLdapStartTls} label={t('platform.ldapStartTls')} />
              <AppSwitch
                checked={ldapInsecureTls}
                onCheckedChange={setLdapInsecureTls}
                label={t('platform.ldapInsecureTls')}
              />
            </div>
            <button
              type="button"
              onClick={() => setShowLdapAdvanced((v) => !v)}
              className="inline-flex cursor-pointer items-center gap-1 text-xs font-medium"
              style={{ color: 'var(--text-secondary)' }}
            >
              {showLdapAdvanced ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
              {showLdapAdvanced ? t('platform.ldapAdvancedHide') : t('platform.ldapAdvancedShow')}
            </button>
          </div>

          {showLdapAdvanced && (
            <div
              className="grid grid-cols-1 gap-2.5 rounded-md border p-3.5 md:grid-cols-12"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              <TextInput
                label={t('platform.ldapUserFilter')}
                value={ldapUserFilter}
                onChange={setLdapUserFilter}
                className="md:col-span-6"
              />
              <TextInput
                label={t('platform.ldapUsernameAttr')}
                value={ldapUsernameAttr}
                onChange={setLdapUsernameAttr}
                className="md:col-span-2"
              />
              <TextInput
                label={t('platform.ldapDisplayNameAttr')}
                value={ldapDisplayNameAttr}
                onChange={setLdapDisplayNameAttr}
                className="md:col-span-2"
              />
              <TextInput
                label={t('platform.ldapEmailAttr')}
                value={ldapEmailAttr}
                onChange={setLdapEmailAttr}
                className="md:col-span-2"
              />
              <TextInput
                label={t('platform.ldapGroupBaseDn')}
                value={ldapGroupBaseDn}
                onChange={setLdapGroupBaseDn}
                placeholder="ou=groups,dc=corp,dc=local"
                className="md:col-span-4"
              />
              <TextInput
                label={t('platform.ldapGroupFilter')}
                value={ldapGroupFilter}
                onChange={setLdapGroupFilter}
                className="md:col-span-6"
              />
              <TextInput
                label={t('platform.ldapGroupNameAttr')}
                value={ldapGroupNameAttr}
                onChange={setLdapGroupNameAttr}
                className="md:col-span-2"
              />
            </div>
          )}

          {upsertLdapMut.isError && (
            <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
              {upsertLdapMut.error.message}
            </div>
          )}
        </form>

        <table className="w-full text-left text-xs">
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(ldapQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td className="px-6 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('platform.ldapEmpty')}
                </td>
              </tr>
            ) : (
              (ldapQuery.data?.items ?? []).map((p) => {
                const tlsMode = p.url.toLowerCase().startsWith('ldaps://')
                  ? 'LDAPS'
                  : p.startTls
                    ? 'StartTLS'
                    : 'LDAP';
                const testResult = ldapTestResults[p.id];
                const isTesting = testingLdapId === p.id;
                return (
                  <tr key={p.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2.5">
                      <div className="flex items-center gap-2">
                        <span
                          className="h-1.5 w-1.5 rounded-full"
                          style={{ backgroundColor: p.enabled ? '#10b981' : 'var(--text-muted)' }}
                        />
                        <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                          {p.name}
                        </span>
                        <span
                          className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                          style={{
                            backgroundColor: 'var(--bg-subtle)',
                            borderColor: 'var(--border-subtle)',
                            color: 'var(--text-muted)',
                          }}
                        >
                          {tlsMode}
                        </span>
                      </div>
                      {testResult && (
                        <div
                          className={`mt-1 inline-flex items-center gap-1 text-[11px] ${
                            testResult.ok
                              ? 'text-emerald-600 dark:text-emerald-400'
                              : 'text-rose-600 dark:text-rose-400'
                          }`}
                        >
                          {testResult.ok ? (
                            <>
                              <Check className="h-3 w-3" />
                              {t('platform.ldapTestOk', { ms: testResult.latencyMs ?? 0 })}
                            </>
                          ) : (
                            t('platform.ldapTestFail', { msg: testResult.error ?? 'error' })
                          )}
                        </div>
                      )}
                    </td>
                    <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                      <div>{p.url}</div>
                      <div className="text-[11px]">{p.userBaseDn}</div>
                    </td>
                    <td className="px-4 py-2.5">
                      <div className="font-mono text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                        {p.bindDn || 'anonymous'}
                      </div>
                      {p.hasBindPassword && (
                        <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {t('platform.ldapPasswordStored')}
                        </span>
                      )}
                    </td>
                    <td className="px-4 py-2.5 uppercase" style={{ color: 'var(--text-secondary)' }}>
                      {p.defaultRole}
                    </td>
                    <td className="px-6 py-2.5 text-right">
                      <div className="inline-flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={isTesting}
                          onClick={() => testLdapMut.mutate(p.id)}
                        >
                          <Plug className="h-3 w-3" />
                          {isTesting ? t('platform.ldapTesting') : t('platform.ldapTestBtn')}
                        </Button>
                        <button
                          type="button"
                          onClick={() => handleEditLdap(p)}
                          className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('platform.ldapEdit')}
                        >
                          <Pencil className="h-3.5 w-3.5" />
                        </button>
                        <button
                          type="button"
                          disabled={deleteLdapMut.isPending}
                          onClick={() => deleteLdapMut.mutate(p.id)}
                          className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </section>

      {/* Repository & Provenance Signing Keys (OpenPGP / Cosign) */}
      <section>
        <div
          className="border-b px-6 py-2 text-xs font-medium"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          <span className="inline-flex items-center gap-1.5">
            <KeyRound className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
            {t('sec.keysTitle')}
          </span>
        </div>

        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!keyName.trim()) return;
            generateKeyMut.mutate();
          }}
          className="space-y-3 border-b px-6 py-4"
          style={{ borderColor: 'var(--border-subtle)' }}
        >
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('sec.keysHint')}
          </p>
          <div className="grid grid-cols-1 items-end gap-2.5 md:grid-cols-12">
            <TextInput
              label={t('sec.keyName')}
              value={keyName}
              onChange={setKeyName}
              required
              placeholder="apt-release-key"
              className="md:col-span-3"
            />
            <AppSelect
              label={t('sec.keyAlgo')}
              value={keyAlgo}
              onValueChange={(v) => {
                if (v === 'rsa-2048' || v === 'rsa-4096' || v === 'ecdsa-p256') setKeyAlgo(v);
              }}
              options={[
                { value: 'rsa-2048', label: 'RSA-2048 (OpenPGP APT/RPM)' },
                { value: 'rsa-4096', label: 'RSA-4096 (OpenPGP APT/RPM)' },
                { value: 'ecdsa-p256', label: 'ECDSA P-256 (Cosign / DSSE)' },
              ]}
              className="md:col-span-3"
            />
            <AppSelect
              label={t('sec.keyScope')}
              value={keyRepoId}
              onValueChange={setKeyRepoId}
              options={[
                { value: '__default__', label: t('sec.keyPlatformDefault') },
                ...(reposQuery.data?.items ?? []).map((r) => ({
                  value: r.id,
                  label: r.name,
                  description: `${r.format} · ${r.type}`,
                })),
              ]}
              className="md:col-span-4"
            />
            <div className="md:col-span-2">
              <Button
                type="submit"
                variant="primary"
                disabled={!keyName.trim() || generateKeyMut.isPending}
                className="w-full"
              >
                {generateKeyMut.isPending ? t('sec.keyGenerating') : t('sec.keyGenerateBtn')}
              </Button>
            </div>
          </div>
          {generateKeyMut.isError && (
            <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
              {generateKeyMut.error.message}
            </div>
          )}
        </form>

        <table className="w-full text-left text-xs">
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(signingKeysQuery.data?.items ?? []).length === 0 ? (
              <tr>
                <td className="px-6 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('sec.keyEmpty')}
                </td>
              </tr>
            ) : (
              (signingKeysQuery.data?.items ?? []).map((k) => {
                const boundRepo = k.repoId ? repoById.get(k.repoId) : undefined;
                const isCopied = copiedKeyId === k.id;
                return (
                  <tr key={k.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2.5">
                      <div className="flex items-center gap-2">
                        <span
                          className="h-1.5 w-1.5 rounded-full"
                          style={{ backgroundColor: k.enabled ? '#10b981' : 'var(--text-muted)' }}
                        />
                        <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                          {k.name}
                        </span>
                        <span
                          className="rounded border px-1.5 py-0.5 font-mono text-[10px] uppercase"
                          style={{
                            backgroundColor: 'var(--bg-subtle)',
                            borderColor: 'var(--border-subtle)',
                            color: 'var(--text-muted)',
                          }}
                        >
                          {k.algorithm}
                        </span>
                      </div>
                      <div className="mt-0.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {t('sec.keyFingerprint')}: {k.fingerprint}
                      </div>
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                      {boundRepo ? `${boundRepo.name} (${boundRepo.format})` : t('sec.keyPlatformDefault')}
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      {k.keyId}
                    </td>
                    <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(k.createdAt)}
                    </td>
                    <td className="whitespace-nowrap px-6 py-2.5 text-right">
                      <div className="inline-flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant="secondary"
                          className="whitespace-nowrap"
                          onClick={() => {
                            void navigator.clipboard.writeText(k.publicKeyArmored);
                            setCopiedKeyId(k.id);
                            setTimeout(() => setCopiedKeyId(''), 1500);
                          }}
                        >
                          {isCopied ? <Check className="h-3 w-3 text-emerald-500" /> : <Copy className="h-3 w-3" />}
                          {isCopied ? t('common.copied') : t('sec.keyCopyPub')}
                        </Button>
                        <button
                          type="button"
                          disabled={deleteKeyMut.isPending}
                          onClick={() => deleteKeyMut.mutate(k.id)}
                          className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500 disabled:opacity-45"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </section>
    </div>
  );
}

function StatusPill({ label, enabled, detail }: { label: string; enabled: boolean; detail?: string }) {
  const { t } = useI18n();
  return (
    <span className="inline-flex items-center gap-1.5">
      <span
        className="h-1.5 w-1.5 rounded-full"
        style={{ backgroundColor: enabled ? '#10b981' : 'var(--text-muted)' }}
      />
      <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
        {label}:
      </span>
      <span style={{ color: enabled ? 'var(--text-secondary)' : 'var(--text-muted)' }}>
        {enabled ? t('common.enabled') : t('common.disabled')}
      </span>
      {detail && (
        <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
          ({detail})
        </span>
      )}
    </span>
  );
}

function ObsMetricCell({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="px-6 py-3.5" style={{ borderColor: 'var(--border-subtle)' }}>
      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div
        className="tabular-nums mt-1 text-lg font-semibold tracking-tight"
        style={{ color: 'var(--text-primary)' }}
      >
        {value}
      </div>
      {sub && (
        <div className="mt-0.5 truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {sub}
        </div>
      )}
    </div>
  );
}
