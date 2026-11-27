import { useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  Building2,
  ExternalLink,
  Globe,
  HardDrive,
  Key,
  KeyRound,
  ListChecks,
  Pencil,
  Plug,
  Plus,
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
import type { LdapProvider } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';

const WEBHOOK_EVENT_PRESETS = [
  'asset.upload',
  'asset.delete',
  'repository.create',
  'repository.delete',
  'migration.complete',
  'security.scan.completed',
] as const;

function parseCommaList(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

export function PlatformPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [gcLimit, setGcLimit] = useState(500);
  const [confirmGcOpen, setConfirmGcOpen] = useState(false);
  const [pendingDeleteKey, setPendingDeleteKey] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteWh, setPendingDeleteWh] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteOidc, setPendingDeleteOidc] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteLdap, setPendingDeleteLdap] = useState<{ id: string; name: string } | null>(null);

  // Dialog states
  const [keyDialogOpen, setKeyDialogOpen] = useState(false);
  const [whDialogOpen, setWhDialogOpen] = useState(false);
  const [oidcDialogOpen, setOidcDialogOpen] = useState(false);
  const [ldapDialogOpen, setLdapDialogOpen] = useState(false);

  // Signing key form
  const [keyName, setKeyName] = useState('');
  const [keyRepoId, setKeyRepoId] = useState('__platform__');
  const [keyAlgo, setKeyAlgo] = useState<'rsa-2048' | 'rsa-4096' | 'ecdsa-p256'>('rsa-2048');

  // Webhook form
  const [whName, setWhName] = useState('');
  const [whUrl, setWhUrl] = useState('');
  const [whSecret, setWhSecret] = useState('');
  const [whEvents, setWhEvents] = useState<string[]>(['asset.upload', 'repository.create']);
  const [selectedWhId, setSelectedWhId] = useState('');

  // OIDC form
  const [oidcName, setOidcName] = useState('');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcRedirect, setOidcRedirect] = useState(`${window.location.origin}/auth/oidc/callback`);
  const [oidcDefaultRole, setOidcDefaultRole] = useState<'member' | 'admin'>('member');

  // LDAP form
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

  // Queries
  const readyQuery = useQuery({
    queryKey: ['ready'],
    refetchInterval: 10000,
    queryFn: async () => unwrap(await getReadiness()),
  });
  const obsQuery = useQuery({
    queryKey: ['observability', 'status'],
    refetchInterval: 8000,
    queryFn: async () => unwrap(await getObservabilityStatus()),
  });
  const reposQuery = useQuery({
    queryKey: ['repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });
  const signingKeysQuery = useQuery({
    queryKey: ['security', 'signing-keys'],
    queryFn: async () => unwrap(await listSigningKeys()),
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

  // Mutations
  const gcMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runBlobGc({ body: { dryRun, limit: gcLimit } })),
    onSuccess: (res) => {
      setConfirmGcOpen(false);
      toast.success(res.dryRun ? t('platform.gcDryRun') : t('toast.gcDone'));
    },
    onError: (err) => toast.apiError(err),
  });

  const generateKeyMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await generateSigningKey({
          body: {
            name: keyName.trim(),
            algorithm: keyAlgo,
            repoId: keyRepoId === '__platform__' ? undefined : keyRepoId,
          },
        }),
      ),
    onSuccess: () => {
      setKeyName('');
      setKeyRepoId('__platform__');
      setKeyAlgo('rsa-2048');
      setKeyDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['security', 'signing-keys'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteKeyMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteSigningKey({ path: { id } })),
    onSuccess: () => {
      setPendingDeleteKey(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['security', 'signing-keys'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const createWhMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createWebhook({
          body: {
            name: whName.trim(),
            url: whUrl.trim(),
            secret: whSecret || undefined,
            events: whEvents.length > 0 ? whEvents : ['*'],
            enabled: true,
          },
        }),
      ),
    onSuccess: () => {
      setWhName('');
      setWhUrl('');
      setWhSecret('');
      setWhDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteWhMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteWebhook({ path: { id } })),
    onSuccess: () => {
      setPendingDeleteWh(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['webhooks'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const replayMut = useMutation({
    mutationFn: async (id: string) => unwrap(await replayWebhookDelivery({ path: { id } })),
    onSuccess: () => {
      toast.success(t('toast.replayed'));
      void qc.invalidateQueries({ queryKey: ['webhooks', selectedWhId, 'deliveries'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const upsertOidcMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertOidcProvider({
          body: {
            name: oidcName.trim(),
            issuerUrl: oidcIssuer.trim(),
            clientId: oidcClientId.trim(),
            redirectUrl: oidcRedirect.trim(),
            defaultRole: oidcDefaultRole,
            enabled: true,
          },
        }),
      ),
    onSuccess: () => {
      setOidcName('');
      setOidcIssuer('');
      setOidcClientId('');
      setOidcDialogOpen(false);
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteOidcMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteOidcProvider({ path: { id } })),
    onSuccess: () => {
      setPendingDeleteOidc(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['oidc', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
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
    setShowLdapAdvanced(false);
  };

  const openEditLdap = (p: LdapProvider) => {
    setEditingLdapId(p.id);
    setLdapName(p.name);
    setLdapUrl(p.url);
    setLdapUserBaseDn(p.userBaseDn);
    setLdapBindDn(p.bindDn ?? '');
    setLdapBindPassword('');
    setLdapUserFilter(p.userFilter);
    setLdapUsernameAttr(p.usernameAttr);
    setLdapDisplayNameAttr(p.displayNameAttr);
    setLdapEmailAttr(p.emailAttr);
    setLdapGroupBaseDn(p.groupBaseDn ?? '');
    setLdapGroupFilter(p.groupFilter ?? '(|(member=%s)(uniqueMember=%s)(memberUid=%s))');
    setLdapGroupNameAttr(p.groupNameAttr ?? 'cn');
    setLdapAdminGroups((p.adminGroups ?? []).join(', '));
    setLdapDefaultRole(p.defaultRole);
    setLdapStartTls(p.startTls);
    setLdapInsecureTls(p.insecureSkipVerify);
    setLdapEnabled(p.enabled);
    setLdapDialogOpen(true);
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
            bindDn: ldapBindDn.trim() || undefined,
            bindPassword: ldapBindPassword || undefined,
            userBaseDn: ldapUserBaseDn.trim(),
            userFilter: ldapUserFilter.trim() || undefined,
            usernameAttr: ldapUsernameAttr.trim() || undefined,
            displayNameAttr: ldapDisplayNameAttr.trim() || undefined,
            emailAttr: ldapEmailAttr.trim() || undefined,
            groupBaseDn: ldapGroupBaseDn.trim() || undefined,
            groupFilter: ldapGroupFilter.trim() || undefined,
            groupNameAttr: ldapGroupNameAttr.trim() || undefined,
            defaultRole: ldapDefaultRole,
            adminGroups: parseCommaList(ldapAdminGroups),
            enabled: ldapEnabled,
          },
        }),
      ),
    onSuccess: () => {
      resetLdapForm();
      setLdapDialogOpen(false);
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['ldap', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteLdapMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteLdapProvider({ path: { id } })),
    onSuccess: () => {
      setPendingDeleteLdap(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['ldap', 'providers'] });
    },
    onError: (err) => toast.apiError(err),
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
      toast.success(t('platform.ldapTestOk', { ms: res.latencyMs }));
    },
    onError: (err, id) => {
      setLdapTestResults((prev) => ({
        ...prev,
        [id]: { ok: false, error: err.message },
      }));
      toast.apiError(err);
    },
    onSettled: () => setTestingLdapId(''),
  });

  const toggleWhEvent = (ev: string) => {
    setWhEvents((prev) => (prev.includes(ev) ? prev.filter((x) => x !== ev) : [...prev, ev]));
  };

  const repoNameById = new Map((reposQuery.data?.items ?? []).map((r) => [r.id, r.name]));
  const signingKeys = signingKeysQuery.data?.items ?? [];
  const webhooks = webhooksQuery.data?.items ?? [];
  const oidcList = oidcQuery.data?.items ?? [];
  const ldapList = ldapQuery.data?.items ?? [];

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
          <Link to="/storage-pools">
            <Button size="sm" variant="secondary">
              <HardDrive className="h-3.5 w-3.5" />
              {t('platform.openPools')}
            </Button>
          </Link>
          <Link to="/jobs">
            <Button size="sm" variant="secondary">
              <ListChecks className="h-3.5 w-3.5" />
              {t('platform.openJobs')}
            </Button>
          </Link>
        </div>
      </div>

      <Tabs.Root defaultValue="health">
        <Tabs.List
          className="flex flex-wrap gap-1 border-b px-6"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <TopTab value="health">{t('platform.tabHealth')}</TopTab>
          <TopTab value="maintenance">
            {t('platform.tabMaintenance')} ({signingKeys.length})
          </TopTab>
          <TopTab value="webhooks">
            Webhooks ({webhooks.length})
          </TopTab>
          <TopTab value="identity">
            {t('platform.tabIdentity')} ({oidcList.length + ldapList.length})
          </TopTab>
        </Tabs.List>

        {/* Tab 1: Health & Telemetry */}
        <Tabs.Content value="health" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          <section className="px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="mb-3 flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Server className="h-4 w-4" style={{ color: 'var(--text-muted)' }} />
                <span className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {t('platform.readinessTitle')}
                </span>
                {readyQuery.data && (
                  <span
                    className={`inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium ${
                      readyQuery.data.status === 'ready'
                        ? 'border-emerald-500/35 bg-emerald-500/12 text-emerald-600 dark:text-emerald-400'
                        : 'border-rose-500/35 bg-rose-500/12 text-rose-600 dark:text-rose-400'
                    }`}
                  >
                    {readyQuery.data.status === 'ready' ? t('platform.readinessReady') : t('platform.readinessNotReady')}
                  </span>
                )}
              </div>
              <Button size="sm" variant="ghost" onClick={() => void readyQuery.refetch()}>
                <RefreshCw className="h-3.5 w-3.5" />
              </Button>
            </div>
            {readyQuery.data && (
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                <div className="rounded-md border px-3.5 py-2.5 text-xs" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                  <div style={{ color: 'var(--text-muted)' }}>{t('platform.readinessReplica')}</div>
                  <div className="mt-0.5 font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                    {readyQuery.data.replicaId} · v{readyQuery.data.version}
                  </div>
                </div>
                {(readyQuery.data.checks ?? []).map((chk) => (
                  <div key={chk.name} className="rounded-md border px-3.5 py-2.5 text-xs" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                    <div className="flex items-center justify-between">
                      <span className="font-mono font-medium" style={{ color: 'var(--text-primary)' }}>{chk.name}</span>
                      <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>{chk.latencyMs} ms</span>
                    </div>
                    <div className="mt-0.5 text-[11px]" style={{ color: chk.status === 'ok' ? '#10b981' : '#f43f5e' }}>
                      {chk.message}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </section>

          <section className="px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
              <div>
                <h2 className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <Activity className="h-4 w-4" style={{ color: 'var(--accent)' }} />
                  {t('platform.obsTitle')}
                </h2>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('platform.obsHint')}
                </p>
              </div>
              <a
                href="/metrics"
                target="_blank"
                rel="noreferrer"
                className="inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-xs font-medium hover:bg-[var(--bg-hover)]"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-secondary)' }}
              >
                <ExternalLink className="h-3.5 w-3.5" />
                {t('platform.obsOpenMetrics')}
              </a>
            </div>
            {obsQuery.data && (
              <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
                <StatCard label={t('platform.obsHttpReqs')} value={obsQuery.data.httpRequestsTotal.toLocaleString()} />
                <StatCard
                  label={t('platform.obsCacheHitRate')}
                  value={`${
                    obsQuery.data.proxyCacheHits + obsQuery.data.proxyCacheMisses > 0
                      ? Math.round(
                          (obsQuery.data.proxyCacheHits /
                            (obsQuery.data.proxyCacheHits + obsQuery.data.proxyCacheMisses)) *
                            100,
                        )
                      : 0
                  }%`}
                  sub={t('platform.obsCacheSub', {
                    hits: obsQuery.data.proxyCacheHits,
                    reval: obsQuery.data.proxyRevalidated,
                    neg: obsQuery.data.proxyNegativeHits,
                  })}
                />
                <StatCard
                  label={t('platform.obsPresignCount')}
                  value={obsQuery.data.presignRedirects.toLocaleString()}
                  sub={t('platform.obsPresignSub', {
                    ttl: obsQuery.data.presignTtlSeconds,
                    min: formatBytes(obsQuery.data.presignMinBytes),
                  })}
                />
                <StatCard
                  label={t('platform.obsRangeNotMod')}
                  value={`${obsQuery.data.rangeRequests} / ${obsQuery.data.notModifiedCount}`}
                  sub={`${t('platform.obsBlobErrors')}: ${obsQuery.data.blobStoreErrors}`}
                />
              </div>
            )}
          </section>
        </Tabs.Content>

        {/* Tab 2: GC & OpenPGP Signing Keys */}
        <Tabs.Content value="maintenance" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          <section className="px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="mb-3">
              <h2 className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                {t('platform.gcTitle')}
              </h2>
              <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('platform.gcHint')}
              </p>
            </div>
            <div className="flex flex-wrap items-end gap-3">
              <NumberInput label="Batch Limit" value={gcLimit} onChange={setGcLimit} min={1} max={10000} step={100} className="w-36" />
              <Button variant="secondary" disabled={gcMut.isPending} onClick={() => gcMut.mutate(true)}>
                {t('platform.gcDryRun')}
              </Button>
              <Button variant="danger" disabled={gcMut.isPending} onClick={() => setConfirmGcOpen(true)}>
                {t('platform.gcRun')}
              </Button>
            </div>
            {gcMut.data && (
              <div className="mt-3 max-w-xl rounded-md border px-3 py-2 text-xs" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)', color: 'var(--text-primary)' }}>
                {gcMut.data.dryRun ? 'Dry-Run' : 'Reclaimed'}: orphaned <b>{gcMut.data.orphanedBlobs}</b>, deleted <b>{gcMut.data.deletedBlobs}</b> ({formatBytes(gcMut.data.reclaimedBytes)}).
              </div>
            )}
          </section>

          <section style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
              <div>
                <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <Key className="h-3.5 w-3.5" />
                  {t('sec.keysTitle')} ({signingKeys.length})
                </span>
              </div>
              <Dialog.Root open={keyDialogOpen} onOpenChange={setKeyDialogOpen}>
                <Dialog.Trigger asChild>
                  <Button size="sm" variant="primary">
                    <Plus className="h-3.5 w-3.5" />
                    {t('sec.keyGenerateBtn')}
                  </Button>
                </Dialog.Trigger>
                <PlatformModal title={t('sec.keyGenerateBtn')}>
                  <form
                    onSubmit={(e: FormEvent) => {
                      e.preventDefault();
                      if (!keyName.trim()) return;
                      generateKeyMut.mutate();
                    }}
                    className="space-y-3.5"
                  >
                    <TextInput label={t('sec.keyName')} value={keyName} onChange={setKeyName} required placeholder="prod-release-pgp" />
                    <AppSelect
                      label={t('sec.keyAlgo')}
                      value={keyAlgo}
                      onValueChange={(v) => {
                        if (v === 'rsa-2048' || v === 'rsa-4096' || v === 'ecdsa-p256') setKeyAlgo(v);
                      }}
                      options={[
                        { value: 'rsa-2048', label: 'RSA-2048 (OpenPGP)' },
                        { value: 'rsa-4096', label: 'RSA-4096 (OpenPGP)' },
                        { value: 'ecdsa-p256', label: 'ECDSA P-256' },
                      ]}
                    />
                    <AppSelect
                      label={t('sec.keyScope')}
                      value={keyRepoId}
                      onValueChange={setKeyRepoId}
                      options={[
                        { value: '__platform__', label: t('sec.keyPlatformDefault') },
                        ...(reposQuery.data?.items ?? [])
                          .filter((r) => r.type === 'hosted')
                          .map((r) => ({ value: r.id, label: `${r.name} (${r.format})` })),
                      ]}
                    />
                    {generateKeyMut.isError && (
                      <div className="text-xs text-rose-600 dark:text-rose-400">{generateKeyMut.error.message}</div>
                    )}
                    <div className="flex justify-end gap-2 pt-1">
                      <Dialog.Close asChild>
                        <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                      </Dialog.Close>
                      <Button type="submit" variant="primary" disabled={!keyName.trim() || generateKeyMut.isPending}>
                        {generateKeyMut.isPending ? t('sec.keyGenerating') : t('sec.keyGenerateBtn')}
                      </Button>
                    </div>
                  </form>
                </PlatformModal>
              </Dialog.Root>
            </div>

            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {signingKeys.length === 0 ? (
                <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('sec.keyEmpty')}
                </div>
              ) : (
                signingKeys.map((k) => (
                  <div key={k.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>{k.name}</span>
                        <span className="rounded border px-1.5 py-0.5 font-mono text-[10px]" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}>
                          {k.algorithm}
                        </span>
                        <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}>
                          {k.repoId ? repoNameById.get(k.repoId) ?? k.repoId.slice(0, 8) : t('sec.keyPlatformDefault')}
                        </span>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        <span>{k.fingerprint}</span>
                        <CopyButton value={k.fingerprint} />
                      </div>
                    </div>
                    <div className="flex shrink-0 items-center gap-1.5">
                      <CopyButton value={k.publicKeyArmored} label={t('sec.keyCopyPub')} />
                      <button
                        type="button"
                        onClick={() => setPendingDeleteKey({ id: k.id, name: k.name })}
                        className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                        style={{ color: 'var(--text-muted)' }}
                        title={t('common.delete')}
                        aria-label={t('common.delete')}
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                ))
              )}
            </div>
          </section>
        </Tabs.Content>

        {/* Tab 3: Webhooks */}
        <Tabs.Content value="webhooks">
          <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('platform.whTitle')} ({webhooks.length})
            </span>
            <Dialog.Root open={whDialogOpen} onOpenChange={setWhDialogOpen}>
              <Dialog.Trigger asChild>
                <Button size="sm" variant="primary">
                  <Plus className="h-3.5 w-3.5" />
                  {t('platform.whAdd')}
                </Button>
              </Dialog.Trigger>
              <PlatformModal title={t('platform.whAdd')}>
                <form
                  onSubmit={(e: FormEvent) => {
                    e.preventDefault();
                    createWhMut.mutate();
                  }}
                  className="space-y-3.5"
                >
                  <TextInput label="Name" value={whName} onChange={setWhName} required placeholder="ci-release-hook" />
                  <TextInput label="Target URL" type="url" value={whUrl} onChange={setWhUrl} required placeholder="https://ci.internal/hooks/arka" leftIcon={<Globe className="h-3.5 w-3.5" />} />
                  <TextInput label="HMAC Secret" type="password" value={whSecret} onChange={setWhSecret} placeholder="optional signing secret" />
                  <div>
                    <div className="mb-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                      {t('platform.whEventsLabel')}
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {WEBHOOK_EVENT_PRESETS.map((ev) => {
                        const selected = whEvents.includes(ev);
                        return (
                          <button
                            key={ev}
                            type="button"
                            onClick={() => toggleWhEvent(ev)}
                            className="cursor-pointer rounded-md border px-2 py-1 font-mono text-[11px] transition-colors"
                            style={{
                              borderColor: selected ? 'var(--accent)' : 'var(--border-subtle)',
                              backgroundColor: selected ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                              color: selected ? 'var(--accent-text)' : 'var(--text-secondary)',
                            }}
                          >
                            {ev}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                  <div className="flex justify-end gap-2 pt-1">
                    <Dialog.Close asChild>
                      <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                    </Dialog.Close>
                    <Button type="submit" variant="primary" disabled={createWhMut.isPending}>
                      {t('platform.whAdd')}
                    </Button>
                  </div>
                </form>
              </PlatformModal>
            </Dialog.Root>
          </div>

          <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {webhooks.length === 0 ? (
              <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('platform.noWebhooks')}
              </div>
            ) : (
              webhooks.map((wh) => (
                <div key={wh.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>{wh.name}</span>
                      <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: wh.enabled ? '#10b981' : 'var(--text-muted)' }}>
                        {wh.enabled ? t('common.enabled') : t('common.disabled')}
                      </span>
                    </div>
                    <div className="flex items-center gap-1 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      <span className="truncate">{wh.url}</span>
                      <CopyButton value={wh.url} />
                    </div>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <Button size="sm" variant="secondary" onClick={() => setSelectedWhId(selectedWhId === wh.id ? '' : wh.id)}>
                      {t('platform.whDeliveries')}
                    </Button>
                    <button
                      type="button"
                      onClick={() => setPendingDeleteWh({ id: wh.id, name: wh.name })}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
                      title={t('common.delete')}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              ))
            )}
          </div>

          {selectedWhId && (
            <div className="border-t px-6 py-4" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
              <div className="mb-2 flex items-center justify-between text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <span>{t('platform.whDeliveries')}</span>
                <button type="button" onClick={() => setSelectedWhId('')} className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]">
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
              {(deliveriesQuery.data?.items ?? []).length === 0 ? (
                <div className="py-4 text-xs" style={{ color: 'var(--text-muted)' }}>—</div>
              ) : (
                <div className="divide-y rounded-md border" style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}>
                  {(deliveriesQuery.data?.items ?? []).map((d) => (
                    <div key={d.id} className="flex items-center justify-between gap-2 px-3 py-2 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="flex items-center gap-2">
                        <span className="font-mono" style={{ color: 'var(--text-primary)' }}>{d.eventAction}</span>
                        <span className={d.success ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400'}>
                          HTTP {d.statusCode} ({d.durationMs}ms)
                        </span>
                      </div>
                      <div className="flex items-center gap-2">
                        <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>{formatDate(d.createdAt)}</span>
                        <Button size="sm" variant="ghost" onClick={() => replayMut.mutate(d.id)}>
                          <RotateCcw className="h-3 w-3" /> {t('platform.whReplay')}
                        </Button>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </Tabs.Content>

        {/* Tab 4: OIDC SSO & LDAP/AD */}
        <Tabs.Content value="identity" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {/* OIDC section */}
          <section style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
              <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <KeyRound className="h-3.5 w-3.5" />
                {t('platform.oidcTitle')} ({oidcList.length})
              </span>
              <Dialog.Root open={oidcDialogOpen} onOpenChange={setOidcDialogOpen}>
                <Dialog.Trigger asChild>
                  <Button size="sm" variant="primary">
                    <Plus className="h-3.5 w-3.5" />
                    {t('platform.oidcSave')}
                  </Button>
                </Dialog.Trigger>
                <PlatformModal title={t('platform.oidcTitle')}>
                  <form
                    onSubmit={(e: FormEvent) => {
                      e.preventDefault();
                      upsertOidcMut.mutate();
                    }}
                    className="space-y-3.5"
                  >
                    <TextInput label="Provider Name" value={oidcName} onChange={setOidcName} required placeholder="corp-okta" />
                    <TextInput label="Issuer URL" type="url" value={oidcIssuer} onChange={setOidcIssuer} required placeholder="https://idp.example.com" />
                    <TextInput label="Client ID" value={oidcClientId} onChange={setOidcClientId} required placeholder="arka-console" />
                    <TextInput label="Redirect URL" type="url" value={oidcRedirect} onChange={setOidcRedirect} required />
                    <AppSelect
                      label={t('platform.ldapDefaultRole')}
                      value={oidcDefaultRole}
                      onValueChange={(v) => {
                        if (v === 'member' || v === 'admin') setOidcDefaultRole(v);
                      }}
                      options={[
                        { value: 'member', label: t('access.roleMember') },
                        { value: 'admin', label: t('access.roleAdmin') },
                      ]}
                    />
                    <div className="flex justify-end gap-2 pt-1">
                      <Dialog.Close asChild>
                        <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                      </Dialog.Close>
                      <Button type="submit" variant="primary" disabled={upsertOidcMut.isPending}>
                        {t('platform.oidcSave')}
                      </Button>
                    </div>
                  </form>
                </PlatformModal>
              </Dialog.Root>
            </div>
            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {oidcList.length === 0 ? (
                <div className="px-6 py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>—</div>
              ) : (
                oidcList.map((p) => (
                  <div key={p.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                    <div className="min-w-0 space-y-0.5">
                      <div className="flex items-center gap-2">
                        <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>{p.name}</span>
                        <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: p.enabled ? '#10b981' : 'var(--text-muted)' }}>
                          {p.enabled ? t('common.enabled') : t('common.disabled')}
                        </span>
                      </div>
                      <div className="flex items-center gap-1 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        <span>{p.issuerUrl}</span>
                        <CopyButton value={p.redirectUrl} label="Callback" />
                      </div>
                    </div>
                    <button
                      type="button"
                      onClick={() => setPendingDeleteOidc({ id: p.id, name: p.name })}
                      className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                      style={{ color: 'var(--text-muted)' }}
                      title={t('common.delete')}
                      aria-label={t('common.delete')}
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ))
              )}
            </div>
          </section>

          {/* LDAP section */}
          <section style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="flex items-center justify-between border-b px-6 py-2.5" style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}>
              <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <Building2 className="h-3.5 w-3.5" />
                {t('platform.ldapTitle')} ({ldapList.length})
              </span>
              <Dialog.Root
                open={ldapDialogOpen}
                onOpenChange={(open) => {
                  setLdapDialogOpen(open);
                  if (!open) resetLdapForm();
                }}
              >
                <Dialog.Trigger asChild>
                  <Button size="sm" variant="primary" onClick={() => resetLdapForm()}>
                    <Plus className="h-3.5 w-3.5" />
                    {t('platform.ldapSave')}
                  </Button>
                </Dialog.Trigger>
                <PlatformModal title={editingLdapId ? t('platform.ldapUpdate') : t('platform.ldapSave')}>
                  <form
                    onSubmit={(e: FormEvent) => {
                      e.preventDefault();
                      upsertLdapMut.mutate();
                    }}
                    className="space-y-3"
                  >
                    <div className="grid grid-cols-2 gap-2.5">
                      <TextInput label={t('platform.ldapName')} value={ldapName} onChange={setLdapName} required placeholder="corp-ad" />
                      <TextInput label={t('platform.ldapUrl')} value={ldapUrl} onChange={setLdapUrl} required placeholder="ldaps://ldap.corp:636" />
                    </div>
                    <TextInput label={t('platform.ldapUserBaseDn')} value={ldapUserBaseDn} onChange={setLdapUserBaseDn} required placeholder="ou=users,dc=corp,dc=local" />
                    <div className="grid grid-cols-2 gap-2.5">
                      <TextInput label={t('platform.ldapBindDn')} value={ldapBindDn} onChange={setLdapBindDn} placeholder="cn=svc,dc=corp,dc=local" />
                      <TextInput label={t('platform.ldapBindPassword')} type="password" value={ldapBindPassword} onChange={setLdapBindPassword} placeholder={editingLdapId ? t('platform.ldapPasswordKeepHint') : '••••••••'} />
                    </div>
                    <AppSelect
                      label={t('platform.ldapDefaultRole')}
                      value={ldapDefaultRole}
                      onValueChange={(v) => {
                        if (v === 'member' || v === 'admin') setLdapDefaultRole(v);
                      }}
                      options={[
                        { value: 'member', label: t('access.roleMember') },
                        { value: 'admin', label: t('access.roleAdmin') },
                      ]}
                    />
                    <TextInput label={t('platform.ldapAdminGroups')} value={ldapAdminGroups} onChange={setLdapAdminGroups} placeholder="cn=admins,ou=groups,dc=corp,dc=local" />
                    <div className="flex flex-wrap gap-4 pt-1">
                      <AppSwitch checked={ldapStartTls} onCheckedChange={setLdapStartTls} label={t('platform.ldapStartTls')} />
                      <AppSwitch checked={ldapInsecureTls} onCheckedChange={setLdapInsecureTls} label={t('platform.ldapInsecureTls')} />
                      <AppSwitch checked={ldapEnabled} onCheckedChange={setLdapEnabled} label={t('platform.ldapEnabled')} />
                    </div>
                    <button
                      type="button"
                      onClick={() => setShowLdapAdvanced((v) => !v)}
                      className="cursor-pointer text-xs hover:underline"
                      style={{ color: 'var(--accent-text)' }}
                    >
                      {showLdapAdvanced ? t('platform.ldapAdvancedHide') : t('platform.ldapAdvancedShow')}
                    </button>
                    {showLdapAdvanced && (
                      <div className="space-y-2.5 rounded-md border p-3" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                        <TextInput label={t('platform.ldapUserFilter')} value={ldapUserFilter} onChange={setLdapUserFilter} />
                        <div className="grid grid-cols-3 gap-2">
                          <TextInput label={t('platform.ldapUsernameAttr')} value={ldapUsernameAttr} onChange={setLdapUsernameAttr} />
                          <TextInput label={t('platform.ldapDisplayNameAttr')} value={ldapDisplayNameAttr} onChange={setLdapDisplayNameAttr} />
                          <TextInput label={t('platform.ldapEmailAttr')} value={ldapEmailAttr} onChange={setLdapEmailAttr} />
                        </div>
                        <TextInput label={t('platform.ldapGroupBaseDn')} value={ldapGroupBaseDn} onChange={setLdapGroupBaseDn} />
                        <div className="grid grid-cols-2 gap-2">
                          <TextInput label={t('platform.ldapGroupFilter')} value={ldapGroupFilter} onChange={setLdapGroupFilter} />
                          <TextInput label={t('platform.ldapGroupNameAttr')} value={ldapGroupNameAttr} onChange={setLdapGroupNameAttr} />
                        </div>
                      </div>
                    )}
                    {upsertLdapMut.isError && (
                      <div className="text-xs text-rose-600 dark:text-rose-400">{upsertLdapMut.error.message}</div>
                    )}
                    <div className="flex justify-end gap-2 pt-1">
                      <Dialog.Close asChild>
                        <Button type="button" variant="secondary">{t('common.cancel')}</Button>
                      </Dialog.Close>
                      <Button type="submit" variant="primary" disabled={upsertLdapMut.isPending}>
                        {editingLdapId ? t('platform.ldapUpdate') : t('platform.ldapSave')}
                      </Button>
                    </div>
                  </form>
                </PlatformModal>
              </Dialog.Root>
            </div>
            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {ldapList.length === 0 ? (
                <div className="px-6 py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('platform.ldapEmpty')}
                </div>
              ) : (
                ldapList.map((p) => {
                  const tr = ldapTestResults[p.id];
                  return (
                    <div key={p.id} className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-3 text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>{p.name}</span>
                          <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: p.enabled ? '#10b981' : 'var(--text-muted)' }}>
                            {p.enabled ? t('common.enabled') : t('common.disabled')}
                          </span>
                          {p.hasBindPassword && (
                            <span className="rounded border px-1.5 py-0.5 text-[10px]" style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}>
                              {t('platform.ldapPasswordStored')}
                            </span>
                          )}
                          {tr && (
                            <span className={tr.ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-600 dark:text-rose-400'}>
                              {tr.ok ? t('platform.ldapTestOk', { ms: tr.latencyMs ?? 0 }) : t('platform.ldapTestFail', { msg: tr.error ?? 'error' })}
                            </span>
                          )}
                        </div>
                        <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {p.url} · {p.userBaseDn}
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <Button size="sm" variant="secondary" disabled={testingLdapId === p.id} onClick={() => testLdapMut.mutate(p.id)}>
                          <Plug className="h-3 w-3" />
                          {testingLdapId === p.id ? t('platform.ldapTesting') : t('platform.ldapTestBtn')}
                        </Button>
                        <Button size="sm" variant="secondary" onClick={() => openEditLdap(p)}>
                          <Pencil className="h-3 w-3" />
                          {t('platform.ldapEdit')}
                        </Button>
                        <button
                          type="button"
                          onClick={() => setPendingDeleteLdap({ id: p.id, name: p.name })}
                          className="cursor-pointer rounded p-1 hover:bg-rose-500/12 hover:text-rose-500"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                          aria-label={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  );
                })
              )}
            </div>
          </section>
        </Tabs.Content>
      </Tabs.Root>

      <ConfirmDialog
        open={confirmGcOpen}
        onOpenChange={setConfirmGcOpen}
        title={t('confirm.runBlobGcTitle')}
        description={t('confirm.runBlobGcDesc')}
        impact={t('confirm.runBlobGcImpact')}
        confirmCheckboxLabel={t('confirm.irreversibleAck')}
        confirmLabel={t('platform.gcRun')}
        loading={gcMut.isPending}
        onConfirm={() => gcMut.mutate(false)}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteKey)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteKey(null);
        }}
        title={t('confirm.deleteSigningKeyTitle')}
        description={t('confirm.deleteSigningKeyDesc')}
        impact={t('confirm.deleteSigningKeyImpact')}
        targetName={pendingDeleteKey?.name}
        confirmText={pendingDeleteKey?.name}
        confirmLabel={t('common.delete')}
        loading={deleteKeyMut.isPending}
        onConfirm={() => {
          if (pendingDeleteKey) deleteKeyMut.mutate(pendingDeleteKey.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteWh)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteWh(null);
        }}
        title={t('confirm.deleteWebhookTitle')}
        description={t('confirm.deleteWebhookDesc')}
        targetName={pendingDeleteWh?.name}
        confirmLabel={t('common.delete')}
        loading={deleteWhMut.isPending}
        onConfirm={() => {
          if (pendingDeleteWh) deleteWhMut.mutate(pendingDeleteWh.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteOidc)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteOidc(null);
        }}
        title={t('confirm.deleteOidcTitle')}
        description={t('confirm.deleteOidcDesc')}
        targetName={pendingDeleteOidc?.name}
        confirmLabel={t('common.delete')}
        loading={deleteOidcMut.isPending}
        onConfirm={() => {
          if (pendingDeleteOidc) deleteOidcMut.mutate(pendingDeleteOidc.id);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteLdap)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteLdap(null);
        }}
        title={t('confirm.deleteLdapTitle')}
        description={t('confirm.deleteLdapDesc')}
        targetName={pendingDeleteLdap?.name}
        confirmLabel={t('common.delete')}
        loading={deleteLdapMut.isPending}
        onConfirm={() => {
          if (pendingDeleteLdap) deleteLdapMut.mutate(pendingDeleteLdap.id);
        }}
      />
    </div>
  );
}

function TopTab({ value, children }: { value: string; children: React.ReactNode }) {
  return (
    <Tabs.Trigger
      value={value}
      className="cursor-pointer border-b-2 border-transparent px-3 py-2.5 text-xs font-medium text-[var(--text-muted)] transition-colors hover:text-[var(--text-primary)] data-[state=active]:border-[var(--accent)] data-[state=active]:text-[var(--text-primary)]"
    >
      {children}
    </Tabs.Trigger>
  );
}

function StatCard({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-md border px-4 py-3" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{label}</div>
      <div className="tabular-nums mt-1 text-lg font-semibold" style={{ color: 'var(--text-primary)' }}>{value}</div>
      {sub && <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>{sub}</div>}
    </div>
  );
}

function PlatformModal({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <Dialog.Portal>
      <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
      <Dialog.Content className="lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-full max-w-lg -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5">
        <div className="mb-4 flex items-center justify-between">
          <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
            {title}
          </Dialog.Title>
          <Dialog.Close className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]" style={{ color: 'var(--text-muted)' }}>
            <X className="h-4 w-4" />
          </Dialog.Close>
        </div>
        {children}
      </Dialog.Content>
    </Dialog.Portal>
  );
}
