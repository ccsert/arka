import { useState, type FormEvent } from 'react';
import { Link, Navigate, useSearchParams, type SetURLSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  CheckCircle2,
  ExternalLink,
  Globe,
  HardDrive,
  Key,
  ListChecks,
  Plus,
  RefreshCw,
  RotateCcw,
  Server,
  Trash2,
  Webhook as WebhookIcon,
  X,
} from 'lucide-react';
import {
  activateSigningKey,
  createWebhook,
  deleteSigningKey,
  deleteWebhook,
  generateSigningKey,
  getObservabilityStatus,
  getReadiness,
  listRepositories,
  listRoutingRules,
  listSigningKeys,
  listWebhookDeliveries,
  listWebhooks,
  replayWebhookDelivery,
  runBlobGc,
} from '../client/sdk.gen';
import { Nexus3CompatCard } from '../components/Nexus3CompatCard';
import { OutboundProxyTab } from '../components/OutboundProxyTab';
import { RoutingRulesTab } from '../components/RoutingRulesTab';
import { ScannerStatusCard } from '../components/ScannerStatusCard';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { CredentialStatusBadge } from '../components/ui/CredentialStatusBadge';
import { EmptyState } from '../components/ui/EmptyState';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge } from '../components/ui/StatusBadge';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { hasCapability, isPlatformAdmin } from '../lib/m2Payloads';
import {
  buildGenerateSigningKeyBody,
  canManageSigningKeys,
  validateGenerateSigningKey,
} from '../lib/m4Payloads';

const WEBHOOK_EVENT_PRESETS = [
  'asset.upload',
  'asset.delete',
  'repository.create',
  'repository.delete',
  'migration.complete',
  'security.scan.completed',
] as const;

export function PlatformPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedTab = searchParams.get('tab');
  if (requestedTab === 'sso' || requestedTab === 'identity') {
    return <Navigate to="/access?tab=sso" replace />;
  }
  return <PlatformTabs searchParams={searchParams} setSearchParams={setSearchParams} />;
}

function PlatformTabs({ searchParams, setSearchParams }: {
  searchParams: URLSearchParams;
  setSearchParams: SetURLSearchParams;
}) {
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();

  const isAdmin = isPlatformAdmin(principal);
  const canManageKeys = canManageSigningKeys(principal);
  const canRouting = hasCapability(principal, 'routing:manage');
  const defaultTab = isAdmin ? 'health' : 'routing';
  const rawTab = searchParams.get('tab') ?? defaultTab;

  const [gcLimit, setGcLimit] = useState(500);
  const [confirmGcOpen, setConfirmGcOpen] = useState(false);
  const [pendingDeleteKey, setPendingDeleteKey] = useState<{ id: string; name: string } | null>(null);
  const [pendingActivateKey, setPendingActivateKey] = useState<{ id: string; name: string } | null>(null);
  const [pendingDeleteWh, setPendingDeleteWh] = useState<{ id: string; name: string } | null>(null);

  const [keyDialogOpen, setKeyDialogOpen] = useState(false);
  const [whDialogOpen, setWhDialogOpen] = useState(false);

  // Signing key form
  const [keyName, setKeyName] = useState('');
  const [keyRepoId, setKeyRepoId] = useState('__platform__');
  const [keyAlgo, setKeyAlgo] = useState<'rsa-2048' | 'rsa-4096' | 'ecdsa-p256'>('rsa-2048');
  const [keyStaged, setKeyStaged] = useState(false);
  const [keyFormError, setKeyFormError] = useState('');

  // Webhook form
  const [whName, setWhName] = useState('');
  const [whUrl, setWhUrl] = useState('');
  const [whSecret, setWhSecret] = useState('');
  const [whEvents, setWhEvents] = useState<string[]>(['asset.upload', 'repository.create']);
  const [selectedWhId, setSelectedWhId] = useState('');

  const activeTab =
    rawTab === 'routing' && canRouting
      ? 'routing'
      : rawTab === 'outbound-proxy' && isAdmin
        ? 'outbound-proxy'
        : (rawTab === 'gc' || rawTab === 'maintenance') && isAdmin
          ? 'gc'
          : rawTab === 'keys' && isAdmin
            ? 'keys'
            : rawTab === 'webhooks' && isAdmin
              ? 'webhooks'
              : defaultTab;

  const handleTabChange = (nextTab: string) => {
    const next = new URLSearchParams(searchParams);
    if (nextTab === defaultTab) next.delete('tab');
    else next.set('tab', nextTab);
    setSearchParams(next, { replace: true });
  };

  // Queries
  const healthActive = isAdmin && activeTab === 'health';
  const readyQuery = useQuery({
    queryKey: ['ready'],
    enabled: healthActive,
    refetchInterval: healthActive ? 10_000 : false,
    queryFn: async ({ signal }) => unwrap(await getReadiness({ signal })),
  });
  const obsQuery = useQuery({
    queryKey: ['observability', 'status'],
    enabled: healthActive,
    refetchInterval: healthActive ? 8_000 : false,
    queryFn: async ({ signal }) => unwrap(await getObservabilityStatus({ signal })),
  });
  const routingCountQuery = useQuery({
    queryKey: ['routing-rules'],
    enabled: canRouting,
    queryFn: async () => unwrap(await listRoutingRules()),
  });
  const reposQuery = useQuery({
    queryKey: ['repositories'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listRepositories()),
  });
  const signingKeysQuery = useQuery({
    queryKey: ['security', 'signing-keys'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listSigningKeys()),
  });
  const webhooksQuery = useQuery({
    queryKey: ['webhooks'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listWebhooks()),
  });
  const deliveriesQuery = useQuery({
    queryKey: ['webhooks', selectedWhId, 'deliveries'],
    enabled: isAdmin && Boolean(selectedWhId),
    queryFn: async () => unwrap(await listWebhookDeliveries({ path: { id: selectedWhId } })),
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
          body: buildGenerateSigningKeyBody({
            name: keyName,
            algorithm: keyAlgo,
            repoId: keyRepoId,
            staged: keyStaged,
          }),
        }),
      ),
    onSuccess: () => {
      setKeyName('');
      setKeyRepoId('__platform__');
      setKeyAlgo('rsa-2048');
      setKeyStaged(false);
      setKeyFormError('');
      setKeyDialogOpen(false);
      toast.success(t('toast.created'));
      void qc.invalidateQueries({ queryKey: ['security', 'signing-keys'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const activateKeyMut = useMutation({
    mutationFn: async (id: string) => unwrap(await activateSigningKey({ path: { id } })),
    onSuccess: () => {
      setPendingActivateKey(null);
      toast.success(t('sec.keyActivatedToast'));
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

  const toggleWhEvent = (ev: string) => {
    setWhEvents((prev) => (prev.includes(ev) ? prev.filter((x) => x !== ev) : [...prev, ev]));
  };

  const repoNameById = new Map((reposQuery.data?.items ?? []).map((r) => [r.id, r.name]));
  const signingKeys = signingKeysQuery.data?.items ?? [];
  const webhooks = webhooksQuery.data?.items ?? [];

  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[19px] font-semibold tracking-[-0.02em]" style={{ color: 'var(--text-primary)' }}>
            {t('platform.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('platform.subtitle')}
          </p>
        </div>
        {isAdmin && (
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
        )}
      </div>

      <Tabs.Root value={activeTab} onValueChange={handleTabChange}>
        <AppTabsList>
          {isAdmin && <AppTabTrigger value="health">{t('platform.tabHealth')}</AppTabTrigger>}
          {canRouting && (
            <AppTabTrigger value="routing">
              {t('platform.tabRouting')} ({routingCountQuery.data?.items?.length ?? 0})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="outbound-proxy">{t('platform.tabOutboundProxy')}</AppTabTrigger>
          )}
          {isAdmin && <AppTabTrigger value="gc">{t('platform.tabStorageGc')}</AppTabTrigger>}
          {isAdmin && (
            <AppTabTrigger value="keys">
              {t('platform.tabSigningKeys')} ({signingKeys.length})
            </AppTabTrigger>
          )}
          {isAdmin && (
            <AppTabTrigger value="webhooks">
              Webhooks ({webhooks.length})
            </AppTabTrigger>
          )}
        </AppTabsList>

        {canRouting && (
          <Tabs.Content value="routing">
            <RoutingRulesTab />
          </Tabs.Content>
        )}

        {isAdmin && (
          <Tabs.Content value="outbound-proxy">
            <OutboundProxyTab />
          </Tabs.Content>
        )}

        {/* Tab 1: Health & Telemetry */}
        {isAdmin && (
          <Tabs.Content value="health" className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            <section className="max-w-5xl px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="mb-3 flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <Server className="h-4 w-4" style={{ color: 'var(--text-muted)' }} />
                <span className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {t('platform.readinessTitle')}
                </span>
                {readyQuery.data && (
                  <StatusBadge tone={readyQuery.data.status === 'ready' ? 'success' : 'danger'}>
                    {readyQuery.data.status === 'ready' ? t('platform.readinessReady') : t('platform.readinessNotReady')}
                  </StatusBadge>
                )}
              </div>
              <Button
                size="sm"
                variant="ghost"
                aria-label={t('common.refresh')}
                title={t('common.refresh')}
                onClick={() => void readyQuery.refetch()}
              >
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
                      <span className="tabular-nums font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>{chk.latencyMs} ms</span>
                    </div>
                    <div
                      className="mt-0.5 text-[11px]"
                      style={{
                        color: chk.status === 'ok' ? 'var(--status-success-text)' : 'var(--status-danger-text)',
                      }}
                    >
                      {chk.status === 'ok' ? t('common.healthy') : chk.message}
                    </div>
                  </div>
                ))}
              </div>
            )}
          </section>

          <section className="max-w-5xl px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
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

          <ScannerStatusCard />

          <Nexus3CompatCard />
        </Tabs.Content>
        )}

        {/* Tab 2: Storage Maintenance (Blob GC) */}
        <Tabs.Content value="gc">
          <div className="max-w-5xl px-6 py-5">
            <section
              className="rounded-lg border p-5"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div className="mb-4">
                <h2 className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {t('platform.gcTitle')}
                </h2>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('platform.gcHint')}
                </p>
              </div>
              <div className="flex flex-wrap items-end gap-3">
                <NumberInput
                  label={t('platform.gcBatchLimit')}
                  value={gcLimit}
                  onChange={setGcLimit}
                  min={1}
                  max={10000}
                  step={100}
                  className="w-40"
                />
                <Button variant="secondary" disabled={gcMut.isPending} onClick={() => gcMut.mutate(true)}>
                  {t('platform.gcDryRun')}
                </Button>
                <Button variant="danger" disabled={gcMut.isPending} onClick={() => setConfirmGcOpen(true)}>
                  {t('platform.gcRun')}
                </Button>
              </div>
              {gcMut.data && (
                <div
                  className="mt-4 max-w-2xl rounded-md border px-3.5 py-2.5 text-xs"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-primary)',
                  }}
                >
                  {t('platform.gcResultSummary', {
                    mode: gcMut.data.dryRun ? t('platform.modeDryRun') : t('platform.modeReclaimed'),
                    orphaned: gcMut.data.orphanedBlobs,
                    deleted: gcMut.data.deletedBlobs,
                    bytes: formatBytes(gcMut.data.reclaimedBytes),
                  })}
                </div>
              )}
            </section>
          </div>
        </Tabs.Content>

        {/* Tab 3: OpenPGP Signing Keys */}
        <Tabs.Content value="keys">
          <div className="max-w-5xl px-6 py-5">
            <section
              className="overflow-hidden rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div
                className="flex items-center justify-between border-b px-5 py-2.5"
                style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
              >
                <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <Key className="h-3.5 w-3.5" />
                  {t('sec.keysTitle')} ({signingKeys.length})
                </span>
                <Button size="sm" variant="primary" onClick={() => setKeyDialogOpen(true)}>
                  <Plus className="h-3.5 w-3.5" />
                  {t('sec.keyGenerateBtn')}
                </Button>
              </div>

              <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {signingKeys.length === 0 ? (
                  <EmptyState compact icon={<Key className="h-4 w-4" />} title={t('sec.keyEmpty')} />
                ) : (
                  signingKeys.map((k) => (
                    <div
                      key={k.id}
                      className="lin-row flex flex-wrap items-center justify-between gap-3 px-5 py-3 text-xs"
                      style={{ borderColor: 'var(--border-subtle)' }}
                    >
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                            {k.name}
                          </span>
                          <span
                            className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-subtle)',
                              color: 'var(--text-secondary)',
                            }}
                          >
                            {k.algorithm}
                          </span>
                          <span
                            className="rounded border px-1.5 py-0.5 text-[10px]"
                            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                          >
                            {k.repoId ? repoNameById.get(k.repoId) ?? k.repoId.slice(0, 8) : t('sec.keyPlatformDefault')}
                          </span>
                          <CredentialStatusBadge
                            configured={k.hasPrivateKey}
                            label={t('cred.privateKeyEscrowed')}
                            unconfiguredLabel={t('cred.unconfigured')}
                            size="xs"
                          />
                          {k.enabled ? (
                            <StatusBadge tone="success" dot={false} className="text-[10px]">
                              {t('sec.keyStatusActive')}
                            </StatusBadge>
                          ) : (
                            <StatusBadge tone="warning" className="text-[10px]">
                              {t('sec.keyStatusStaged')}
                            </StatusBadge>
                          )}
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          <span>{k.fingerprint}</span>
                          <CopyButton value={k.fingerprint} />
                        </div>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <CopyButton value={k.publicKeyArmored} label={t('sec.keyCopyPub')} />
                        {canManageKeys && !k.enabled && (
                          <Button
                            size="sm"
                            variant="primary"
                            disabled={activateKeyMut.isPending}
                            onClick={() => setPendingActivateKey({ id: k.id, name: k.name })}
                          >
                            <CheckCircle2 className="h-3.5 w-3.5" />
                            {t('sec.keyActivateBtn')}
                          </Button>
                        )}
                        <button
                          type="button"
                          onClick={() => setPendingDeleteKey({ id: k.id, name: k.name })}
                          className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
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
          </div>
        </Tabs.Content>

        {/* Tab 4: Webhooks */}
        <Tabs.Content value="webhooks">
          <div className="max-w-5xl space-y-4 px-6 py-5">
            <section
              className="overflow-hidden rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div
                className="flex items-center justify-between border-b px-5 py-2.5"
                style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
              >
                <span className="flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <WebhookIcon className="h-3.5 w-3.5" />
                  {t('platform.whTitle')} ({webhooks.length})
                </span>
                <Button size="sm" variant="primary" onClick={() => setWhDialogOpen(true)}>
                  <Plus className="h-3.5 w-3.5" />
                  {t('platform.whAdd')}
                </Button>
              </div>

              <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {webhooks.length === 0 ? (
                  <EmptyState compact icon={<WebhookIcon className="h-4 w-4" />} title={t('platform.noWebhooks')} />
                ) : (
                  webhooks.map((wh) => (
                    <div
                      key={wh.id}
                      className="lin-row flex flex-wrap items-center justify-between gap-3 px-5 py-3 text-xs"
                      style={{ borderColor: 'var(--border-subtle)' }}
                    >
                      <div className="min-w-0 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                            {wh.name}
                          </span>
                          <StatusBadge tone={wh.enabled ? 'success' : 'neutral'} dot={false}>
                            {wh.enabled ? t('common.enabled') : t('common.disabled')}
                          </StatusBadge>
                          <CredentialStatusBadge
                            configured={wh.hasSecret}
                            label={t('cred.hmacSecretEncrypted')}
                            unconfiguredLabel={t('cred.hmacUnconfigured')}
                            size="xs"
                          />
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
                          className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)]"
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
                <div
                  className="border-t px-5 py-4"
                  style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
                >
                  <div className="mb-2 flex items-center justify-between text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                    <span>{t('platform.whDeliveries')}</span>
                    <button
                      type="button"
                      onClick={() => setSelectedWhId('')}
                      aria-label={t('common.close')}
                      title={t('common.close')}
                      className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  </div>
                  {(deliveriesQuery.data?.items ?? []).length === 0 ? (
                    <div className="py-4 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('platform.whNoDeliveries')}
                    </div>
                  ) : (
                    <div
                      className="divide-y rounded-md border"
                      style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
                    >
                      {(deliveriesQuery.data?.items ?? []).map((d) => (
                        <div
                          key={d.id}
                          className="flex items-center justify-between gap-2 px-3 py-2 text-xs"
                          style={{ borderColor: 'var(--border-subtle)' }}
                        >
                          <div className="flex items-center gap-2">
                            <span className="font-mono" style={{ color: 'var(--text-primary)' }}>
                              {d.eventAction}
                            </span>
                            <span
                              className="tabular-nums font-medium"
                              style={{
                                color: d.success ? 'var(--status-success-text)' : 'var(--status-danger-text)',
                              }}
                            >
                              HTTP {d.statusCode} ({d.durationMs}ms)
                            </span>
                          </div>
                          <div className="flex items-center gap-2">
                            <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {formatDate(d.createdAt)}
                            </span>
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
            </section>
          </div>
        </Tabs.Content>
      </Tabs.Root>

      {/* Generate Signing Key Modal */}
      <Modal
        open={keyDialogOpen}
        onOpenChange={(open) => {
          setKeyDialogOpen(open);
          if (!open) setKeyFormError('');
        }}
        title={t('sec.keyGenerateBtn')}
        size="lg"
      >
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            const err = validateGenerateSigningKey({
              name: keyName,
              repoId: keyRepoId,
              staged: keyStaged,
            });
            if (err === 'missing_name') return;
            if (err === 'staged_requires_repo') {
              setKeyFormError(t('sec.keyStagedNeedsRepo'));
              return;
            }
            setKeyFormError('');
            generateKeyMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput
            label={t('sec.keyName')}
            value={keyName}
            onChange={(v) => {
              setKeyName(v);
              setKeyFormError('');
            }}
            required
            placeholder="prod-apt-release-2026"
          />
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
            onValueChange={(v) => {
              setKeyRepoId(v);
              setKeyFormError('');
              if (v === '__platform__' && keyStaged) {
                setKeyStaged(false);
              }
            }}
            searchable
            options={[
              { value: '__platform__', label: t('sec.keyPlatformDefault') },
              ...(reposQuery.data?.items ?? [])
                .filter((r) => r.type === 'hosted')
                .map((r) => ({ value: r.id, label: `${r.name} (${r.format})` })),
            ]}
          />
          <div
            className="rounded-md border px-3 py-2.5"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
          >
            <AppSwitch
              checked={keyStaged}
              disabled={keyRepoId === '__platform__'}
              onCheckedChange={(checked) => {
                setKeyStaged(checked);
                setKeyFormError('');
              }}
              label={t('sec.keyStagedLabel')}
              description={
                keyRepoId === '__platform__'
                  ? t('sec.keyStagedNeedsRepo')
                  : t('sec.keyStagedHint')
              }
            />
          </div>
          {(keyFormError || generateKeyMut.isError) && (
            <div className="text-xs" style={{ color: 'var(--status-danger-text)' }}>
              {keyFormError || generateKeyMut.error?.message}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setKeyDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              variant="primary"
              disabled={!keyName.trim() || (keyStaged && keyRepoId === '__platform__') || generateKeyMut.isPending}
            >
              {generateKeyMut.isPending ? t('sec.keyGenerating') : t('sec.keyGenerateBtn')}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Create Webhook Modal */}
      <Modal open={whDialogOpen} onOpenChange={setWhDialogOpen} title={t('platform.whAdd')} size="lg">
        <form
          onSubmit={(e: FormEvent) => {
            e.preventDefault();
            createWhMut.mutate();
          }}
          className="space-y-3.5"
        >
          <TextInput label={t('platform.whName')} value={whName} onChange={setWhName} required placeholder="ci-release-hook" />
          <TextInput label={t('platform.whTargetUrl')} type="url" value={whUrl} onChange={setWhUrl} required placeholder="https://ci.internal/hooks/arka" leftIcon={<Globe className="h-3.5 w-3.5" />} />
          <TextInput label={t('platform.whSecret')} type="password" value={whSecret} onChange={setWhSecret} placeholder="••••••••" />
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
            <Button type="button" variant="secondary" onClick={() => setWhDialogOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" variant="primary" disabled={createWhMut.isPending}>
              {t('platform.whAdd')}
            </Button>
          </div>
        </form>
      </Modal>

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
        open={Boolean(pendingActivateKey)}
        onOpenChange={(open) => {
          if (!open) setPendingActivateKey(null);
        }}
        title={t('confirm.activateKeyTitle')}
        description={t('confirm.activateKeyDesc')}
        targetName={pendingActivateKey?.name}
        confirmLabel={activateKeyMut.isPending ? t('sec.keyActivating') : t('confirm.activateKeyBtn')}
        variant="warning"
        loading={activateKeyMut.isPending}
        onConfirm={() => {
          if (pendingActivateKey) activateKeyMut.mutate(pendingActivateKey.id);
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
    </div>
  );
}

function StatCard({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-md border px-4 py-3" style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div className="tabular-nums mt-1 text-lg font-semibold" style={{ color: 'var(--text-primary)' }}>
        {value}
      </div>
      {sub && (
        <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {sub}
        </div>
      )}
    </div>
  );
}
