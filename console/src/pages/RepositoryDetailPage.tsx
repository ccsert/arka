import { repositoryAssetPage } from '../lib/repositoryQueries';
import { useEffect, useMemo, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowLeft,
  ArrowUpRight,
  Check,
  Copy,
  Filter,
  Gauge,
  Globe,
  HardDrive,
  Info,
  Layers,
  Lock,
  RefreshCw,
  Shield,
  ShieldCheck,
  Trash2,
  User as UserIcon,
  Users,
  Zap,
} from 'lucide-react';
import {
  deleteRepositoryAsset,
  deleteRepositoryGrant,
  enqueueJob,
  getRepository,
  getRepositoryRetention,
  getRepositorySnippets,
  listAssetSignatures,
  listContentSelectors,
  listFormats,
  listRepositoryGrants,
  listRepositories,
  listRepositoryScans,
  listTeams,
  listUsers,
  promoteRepository,
  runRepositoryRetention,
  updateRepository,
  upsertRepositoryGrant,
  upsertRepositoryRetention,
} from '../client/sdk.gen';
import type {
  ContentSelector,
  RepositoryFormatConfig,
  Team,
  UpstreamConfigInputWritable,
  User,
  VulnerabilityScan,
} from '../client/types.gen';
import { FormatAdvancedConfigSection } from '../components/FormatAdvancedConfigSection';
import { ProxyGovernanceSection } from '../components/ProxyGovernanceSection';
import { RepositoryBrowser } from '../components/RepositoryBrowser';
import { RepositorySecurityTab } from '../components/RepositorySecurityTab';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { CredentialStatusBadge } from '../components/ui/CredentialStatusBadge';
import { ErrorState } from '../components/ui/ErrorState';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { GroupMemberOrderEditor } from '../components/ui/GroupMemberOrderEditor';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge } from '../components/ui/StatusBadge';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { WritePolicyBadge, WritePolicySelector } from '../components/ui/WritePolicyBadge';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useBreadcrumbDetail } from '../lib/breadcrumb';
import { copyToClipboard } from '../lib/clipboard';
import { useI18n } from '../lib/i18n';
import {
  buildUpdateRepositoryWritePolicy,
  buildUpdateUpstreamPayload,
  getWritePolicyChangeRisk,
  type WritePolicy,
  type WritePolicyChangeRisk,
} from '../lib/m1Payloads';
import {
  buildUpsertGrantBody,
  hasCapability,
  hasRepoAction,
  isPlatformAdmin,
} from '../lib/m2Payloads';
import { canShowDirectoryDeleteEntry } from '../lib/m3Payloads';
import {
  buildStreamingDownloadPatch,
  hasSemanticRetentionSummary,
  isM4AdvancedConfigFormat,
  resolveRetentionVersionGrouping,
} from '../lib/m4Payloads';

export function RepositoryDetailPage({ publicMode = false }: { publicMode?: boolean }) {
  const { id = '' } = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();

  const initialTabParam = searchParams.get('tab');
  const [tab, setTab] = useState(
    initialTabParam && ['assets', 'snippets', 'security', 'retention', 'settings'].includes(initialTabParam)
      ? initialTabParam
      : 'assets',
  );
  const initialUploadOpen = searchParams.get('action') === 'upload';

  const isAdmin = !publicMode && isPlatformAdmin(principal);
  const canManageRouting = !publicMode && hasCapability(principal, 'routing:manage');
  const canManageSelectors = !publicMode && hasCapability(principal, 'selector:manage');
  const canManageWaivers = !publicMode && hasCapability(principal, 'security:waiver:manage');

  const [confirmPromoteOpen, setConfirmPromoteOpen] = useState(false);
  const [confirmExecRetentionOpen, setConfirmExecRetentionOpen] = useState(false);
  const [pendingDeleteAsset, setPendingDeleteAsset] = useState<string | null>(null);
  const [pendingDeleteGrant, setPendingDeleteGrant] = useState<{ id: string; label: string } | null>(null);

  const [copiedTitle, setCopiedTitle] = useState('');

  const [maxAgeDays, setMaxAgeDays] = useState(30);
  const [keepLastVersions, setKeepLastVersions] = useState(5);
  const [pathPrefix, setPathPrefix] = useState('');
  const [includeRegex, setIncludeRegex] = useState('');
  const [excludeRegex, setExcludeRegex] = useState('');
  const [minSizeBytes, setMinSizeBytes] = useState(0);
  const [retentionEnabled, setRetentionEnabled] = useState(true);

  const [grantSubjectType, setGrantSubjectType] = useState<'user' | 'team'>('user');
  const [grantTargetId, setGrantTargetId] = useState('');
  const [grantPermission, setGrantPermission] = useState<'read' | 'write' | 'admin'>('read');
  const [grantPathPrefix, setGrantPathPrefix] = useState('');
  const [grantSelectorId, setGrantSelectorId] = useState('__none__');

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

  const [writePolicy, setWritePolicy] = useState<WritePolicy>('allow');
  const [writePolicySaved, setWritePolicySaved] = useState(false);
  const [pendingWritePolicyRisk, setPendingWritePolicyRisk] = useState<{
    risk: Exclude<WritePolicyChangeRisk, null>;
    next: WritePolicy;
  } | null>(null);

  const [quotaMiB, setQuotaMiB] = useState(0);
  const [quotaWarnPercent, setQuotaWarnPercent] = useState(80);
  const [quotaSaved, setQuotaSaved] = useState(false);
  const [reindexJobId, setReindexJobId] = useState('');
  const [groupMembers, setGroupMembers] = useState<string[]>([]);
  const [groupSaved, setGroupSaved] = useState(false);
  const [groupError, setGroupError] = useState('');

  const repoQuery = useQuery({
    queryKey: ['repository', id],
    enabled: Boolean(id),
    queryFn: async () => unwrap(await getRepository({ path: { id } })),
  });

  const formatsQuery = useQuery({
    queryKey: ['formats'],
    enabled: !publicMode,
    staleTime: 60_000,
    queryFn: async () => unwrap(await listFormats()),
  });

  useBreadcrumbDetail(repoQuery.data?.name);

  const canRepoAdmin = !publicMode && hasRepoAction(repoQuery.data, 'admin');
  const canRepoWrite = !publicMode && hasRepoAction(repoQuery.data, 'write');
  const canDirectoryDelete = canShowDirectoryDeleteEntry({
    publicMode,
    repo: repoQuery.data,
    formats: formatsQuery.data?.items,
  });
  const canReadScans =
    !publicMode &&
    (hasRepoAction(repoQuery.data, 'read') || hasCapability(principal, 'security:scan:read'));
  const canViewSecurity =
    !publicMode &&
    Boolean(principal?.authenticated) &&
    (hasRepoAction(repoQuery.data, 'read') || canReadScans || canManageWaivers || canRepoAdmin);

  useEffect(() => {
    const qpTab = searchParams.get('tab');
    if (qpTab && ['assets', 'snippets', 'security', 'retention', 'settings'].includes(qpTab)) {
      setTab(qpTab);
    }
  }, [searchParams]);

  const handleTabChange = (nextTab: string) => {
    setTab(nextTab);
    const next = new URLSearchParams(searchParams);
    if (nextTab === 'assets') next.delete('tab');
    else next.set('tab', nextTab);
    next.delete('action');
    setSearchParams(next, { replace: true });
  };

  const assetsQuery = useQuery({
    ...repositoryAssetPage(id),
    enabled: Boolean(id) && (tab === 'assets' || tab === 'security'),
  });

  const snippetsQuery = useQuery({
    queryKey: ['repository', id, 'snippets'],
    enabled: Boolean(id) && tab === 'snippets',
    queryFn: async () => unwrap(await getRepositorySnippets({ path: { id } })),
  });

  const retentionQuery = useQuery({
    queryKey: ['repository', id, 'retention'],
    enabled: tab === 'retention' && Boolean(id) && isAdmin,
    retry: false,
    queryFn: async () => unwrap(await getRepositoryRetention({ path: { id } })),
  });

  const grantsQuery = useQuery({
    queryKey: ['repository', id, 'grants'],
    enabled: tab === 'settings' && Boolean(id) && canRepoAdmin,
    queryFn: async () => unwrap(await listRepositoryGrants({ path: { id } })),
  });

  const usersQuery = useQuery({
    queryKey: ['users'],
    enabled: tab === 'settings' && isAdmin,
    queryFn: async () => unwrap(await listUsers()),
  });

  const teamsQuery = useQuery({
    queryKey: ['teams'],
    enabled: tab === 'settings' && isAdmin,
    queryFn: async () => unwrap(await listTeams()),
  });

  const contentSelectorsQuery = useQuery({
    queryKey: ['security', 'content-selectors'],
    enabled: tab === 'settings' && canRepoAdmin && canManageSelectors,
    retry: false,
    queryFn: async () => unwrap(await listContentSelectors()),
  });

  const formatReposQuery = useQuery({
    queryKey: ['repositories', repoQuery.data?.format],
    enabled:
      tab === 'settings' &&
      canRepoAdmin &&
      repoQuery.data?.type === 'group' &&
      Boolean(repoQuery.data?.format),
    queryFn: async () =>
      unwrap(await listRepositories({ query: { format: repoQuery.data?.format } })),
  });

  const userById = useMemo(() => {
    const map = new Map<string, User>();
    for (const u of usersQuery.data?.items ?? []) {
      map.set(u.id, u);
    }
    return map;
  }, [usersQuery.data]);

  const teamById = useMemo(() => {
    const map = new Map<string, Team>();
    for (const team of teamsQuery.data?.items ?? []) {
      map.set(team.id, team);
    }
    return map;
  }, [teamsQuery.data]);

  const selectorById = useMemo(() => {
    const map = new Map<string, ContentSelector>();
    for (const sel of contentSelectorsQuery.data?.items ?? []) {
      map.set(sel.id, sel);
    }
    return map;
  }, [contentSelectorsQuery.data]);

  const scansOverviewQuery = useQuery({
    queryKey: ['repository', id, 'security', 'scans'],
    enabled: tab === 'assets' && Boolean(id) && canReadScans,
    retry: false,
    queryFn: async () => unwrap(await listRepositoryScans({ path: { id }, query: { limit: 200 } })),
  });

  const sigsOverviewQuery = useQuery({
    queryKey: ['repository', id, 'security', 'signatures'],
    enabled: tab === 'assets' && Boolean(id) && !publicMode && hasRepoAction(repoQuery.data, 'read'),
    retry: false,
    queryFn: async () => unwrap(await listAssetSignatures({ path: { id } })),
  });

  const latestScanByPath = useMemo(() => {
    const map = new Map<string, VulnerabilityScan>();
    for (const scan of scansOverviewQuery.data?.items ?? []) {
      if (!map.has(scan.assetPath)) {
        map.set(scan.assetPath, scan);
      }
    }
    return map;
  }, [scansOverviewQuery.data]);

  const verifiedPaths = useMemo(() => {
    const set = new Set<string>();
    for (const sig of sigsOverviewQuery.data?.items ?? []) {
      if (sig.verified) set.add(sig.assetPath);
    }
    return set;
  }, [sigsOverviewQuery.data]);

  useEffect(() => {
    if (retentionQuery.data) {
      setMaxAgeDays(retentionQuery.data.maxAgeDays);
      setKeepLastVersions(retentionQuery.data.keepLastVersions);
      setPathPrefix(retentionQuery.data.pathPrefix);
      setIncludeRegex(retentionQuery.data.includeRegex ?? '');
      setExcludeRegex(retentionQuery.data.excludeRegex ?? '');
      setMinSizeBytes(retentionQuery.data.minSizeBytes ?? 0);
      setRetentionEnabled(retentionQuery.data.enabled);
    }
  }, [retentionQuery.data]);

  useEffect(() => {
    const up = repoQuery.data?.upstream;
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
  }, [repoQuery.data?.upstream]);

  useEffect(() => {
    if (repoQuery.data) {
      setWritePolicy(repoQuery.data.writePolicy);
      setQuotaMiB(Math.round((repoQuery.data.quotaBytes ?? 0) / (1024 * 1024)));
      setQuotaWarnPercent(repoQuery.data.quotaWarnPercent ?? 80);
      setGroupMembers(repoQuery.data.memberIds ?? []);
    }
  }, [repoQuery.data]);

  const reindexMut = useMutation({
    mutationFn: async () =>
      unwrap(await enqueueJob({ body: { kind: 'metadata_reindex', repoId: id } })),
    onSuccess: (job) => {
      setReindexJobId(job.id);
      toast.success(t('toast.jobEnqueued'));
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const promoteMut = useMutation({
    mutationFn: async () => unwrap(await promoteRepository({ path: { id } })),
    onSuccess: () => {
      setConfirmPromoteOpen(false);
      toast.success(t('toast.promoted'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const updateSettingsMut = useMutation({
    mutationFn: async (patch: {
      anonymousRead?: boolean;
      online?: boolean;
      writePolicy?: WritePolicy;
      quotaBytes?: number;
      quotaWarnPercent?: number;
      memberIds?: string[];
      upstream?: UpstreamConfigInputWritable;
      formatConfig?: RepositoryFormatConfig;
    }) => unwrap(await updateRepository({ path: { id }, body: patch })),
    onSuccess: () => {
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const saveRetentionMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await upsertRepositoryRetention({
          path: { id },
          body: {
            enabled: retentionEnabled,
            maxAgeDays,
            keepLastVersions,
            pathPrefix,
            includeRegex: includeRegex.trim(),
            excludeRegex: excludeRegex.trim(),
            minSizeBytes,
          },
        }),
      ),
    onSuccess: () => {
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', id, 'retention'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const runRetentionMut = useMutation({
    mutationFn: async (dryRun: boolean) =>
      unwrap(await runRepositoryRetention({ path: { id }, body: { dryRun } })),
    onSuccess: (res) => {
      setConfirmExecRetentionOpen(false);
      toast.success(res.dryRun ? t('repoDetail.dryRun') : t('toast.retentionDone'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteAssetMut = useMutation({
    mutationFn: async (assetPath: string) =>
      unwrapVoid(await deleteRepositoryAsset({ path: { id }, query: { path: assetPath } })),
    onSuccess: () => {
      setPendingDeleteAsset(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
    onError: (err) => toast.apiError(err),
  });

  const upsertGrantMut = useMutation({
    mutationFn: async () => {
      const body = buildUpsertGrantBody({
        subjectType: grantSubjectType,
        targetId: grantTargetId,
        permission: grantPermission,
        pathPrefix: grantPathPrefix,
        selectorId: grantSelectorId,
      });
      return unwrap(await upsertRepositoryGrant({ path: { id }, body }));
    },
    onSuccess: () => {
      setGrantTargetId('');
      setGrantPermission('read');
      setGrantPathPrefix('');
      setGrantSelectorId('__none__');
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', id, 'grants'] });
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
    onError: (err) => toast.apiError(err),
  });

  const deleteGrantMut = useMutation({
    mutationFn: async (grantId: string) =>
      unwrapVoid(await deleteRepositoryGrant({ path: { id, grantId } })),
    onSuccess: () => {
      setPendingDeleteGrant(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repository', id, 'grants'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const repo = repoQuery.data;
  if (repoQuery.isError) {
    return (
      <ErrorState
        error={repoQuery.error}
        onRetry={() => void repoQuery.refetch()}
        backTo={publicMode ? '/public' : '/repositories'}
        backLabel={publicMode ? t('nav.publicBrowse') : t('repos.title')}
      />
    );
  }
  if (!repo) {
    return (
      <div className="px-6 py-8 text-xs" style={{ color: 'var(--text-muted)' }}>
        {t('common.loading')}
      </div>
    );
  }

  const copySnippet = async (title: string, content: string) => {
    const ok = await copyToClipboard(content);
    if (ok) {
      setCopiedTitle(title);
      toast.success(t('common.copied'), { durationMs: 2000 });
      window.setTimeout(() => setCopiedTitle(''), 1500);
    } else {
      toast.error(t('toast.copyFailed'));
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      {/* Compact single-strip repository header */}
      <div
        className="flex shrink-0 flex-wrap items-center justify-between gap-2.5 border-b px-6 py-2.5"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div className="flex min-w-0 flex-wrap items-center gap-2.5">
          <Link
            to={publicMode ? '/public' : '/repositories'}
            className="inline-flex items-center gap-1 rounded p-1 text-xs transition-colors hover:bg-[var(--bg-hover)]"
            style={{ color: 'var(--text-muted)' }}
            title={publicMode ? t('nav.publicBrowse') : t('repos.title')}
            aria-label={publicMode ? t('nav.publicBrowse') : t('repos.title')}
          >
            <ArrowLeft className="h-3.5 w-3.5" />
          </Link>
          <FormatIcon format={repo.format} size="md" framed />
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1
                className="text-[17px] font-semibold tracking-[-0.02em]"
                style={{ color: 'var(--text-primary)' }}
              >
                {repo.name}
              </h1>
              <span
                className="rounded border px-1.5 py-0.25 font-mono text-[10px]"
                style={{
                  borderColor: 'var(--border-subtle)',
                  backgroundColor: 'var(--bg-subtle)',
                  color: 'var(--text-muted)',
                }}
              >
                {repo.format}
              </span>
              <RepoTypeBadge type={repo.type} />
              <AccessBadge anonymousRead={repo.anonymousRead} />
              {repo.type === 'hosted' && <WritePolicyBadge policy={repo.writePolicy} />}
              {repo.type === 'proxy' && repo.proxyPolicy?.outboundBlocked && (
                <StatusBadge tone="warning">
                  {t('proxyPolicy.outboundBlockedBadge')}
                </StatusBadge>
              )}
            </div>

            <div className="mt-0.5 flex flex-wrap items-center gap-3 text-xs">
              <span
                className="inline-flex items-center gap-1 font-mono text-[11px]"
                style={{ color: 'var(--text-muted)' }}
              >
                <span>{repo.endpointUrl}</span>
                <CopyButton value={repo.endpointUrl} />
              </span>

              {repo.quotaBytes > 0 && (
                <span className="inline-flex items-center gap-2" style={{ color: 'var(--text-secondary)' }}>
                  <span
                    className="h-1.5 w-24 overflow-hidden rounded-full"
                    style={{ backgroundColor: 'var(--bg-active)' }}
                  >
                    <span
                      className="block h-full rounded-full"
                      style={{
                        width: `${Math.min(100, Math.max(0, repo.quotaUsagePercent))}%`,
                        backgroundColor:
                          repo.quotaStatus === 'exceeded'
                            ? 'var(--status-danger-base)'
                            : repo.quotaStatus === 'warning'
                              ? 'var(--status-warning-base)'
                              : 'var(--accent)',
                      }}
                    />
                  </span>
                  <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {t('repoDetail.quotaUsed', {
                      used: formatBytes(repo.totalBytes),
                      limit: formatBytes(repo.quotaBytes),
                      pct: Math.round(repo.quotaUsagePercent),
                    })}
                  </span>
                </span>
              )}
            </div>
          </div>
        </div>

        {isAdmin && repo.type === 'proxy' && (
          <Button
            size="sm"
            variant="success"
            disabled={promoteMut.isPending}
            onClick={() => setConfirmPromoteOpen(true)}
          >
            <ArrowUpRight className="h-3.5 w-3.5" />
            {t('repoDetail.promote')}
          </Button>
        )}
      </div>

      <Tabs.Root value={tab} onValueChange={handleTabChange} className="flex min-h-0 flex-1 flex-col">
        <AppTabsList>
          <AppTabTrigger value="assets">
            {t('repoDetail.tabAssets')} ({assetsQuery.data?.total ?? repo.assetCount})
          </AppTabTrigger>
          <AppTabTrigger value="snippets">{t('repoDetail.tabSnippets')}</AppTabTrigger>
          {canViewSecurity && (
            <AppTabTrigger value="security">{t('repoDetail.tabSecurity')}</AppTabTrigger>
          )}
          {isAdmin && <AppTabTrigger value="retention">{t('repoDetail.tabRetention')}</AppTabTrigger>}
          {canRepoAdmin && <AppTabTrigger value="settings">{t('repoDetail.tabSettings')}</AppTabTrigger>}
        </AppTabsList>

        <Tabs.Content value="assets" className="min-h-0 flex-1 data-[state=inactive]:hidden">
          <RepositoryBrowser
            repo={repo}
            totalAssetCount={assetsQuery.data?.total ?? repo.assetCount}
            canWrite={canRepoWrite}
            canDirectoryDelete={canDirectoryDelete}
            initialUploadOpen={initialUploadOpen}
            latestScanByPath={latestScanByPath}
            verifiedPaths={verifiedPaths}
            onDeleteAsset={(path) => setPendingDeleteAsset(path)}
            deletingAsset={deleteAssetMut.isPending}
          />
        </Tabs.Content>

        <Tabs.Content value="snippets" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
          <div className="max-w-5xl divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {(snippetsQuery.data?.items ?? []).map((sn) => (
              <div key={sn.title} className="px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <div className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                      {sn.title}
                    </div>
                    <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {sn.description}
                    </p>
                  </div>
                  <Button size="sm" variant="secondary" onClick={() => void copySnippet(sn.title, sn.content)}>
                    {copiedTitle === sn.title ? (
                      <>
                        <Check className="h-3.5 w-3.5" style={{ color: 'var(--status-success-text)' }} />
                        {t('common.copied')}
                      </>
                    ) : (
                      <>
                        <Copy className="h-3.5 w-3.5" />
                        {t('common.copy')}
                      </>
                    )}
                  </Button>
                </div>
                <pre
                  className="mt-3 overflow-x-auto rounded-md border p-3.5 font-mono text-xs leading-relaxed"
                  style={{
                    backgroundColor: 'var(--bg-code)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-code)',
                  }}
                >
                  {sn.content}
                </pre>
              </div>
            ))}
          </div>
        </Tabs.Content>

        {canViewSecurity && (
          <Tabs.Content value="security" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
            <RepositorySecurityTab
              repoId={id}
              repoType={repo.type}
              canAdmin={isAdmin}
              canManageWaivers={canManageWaivers}
              canAttachEvidence={canRepoWrite}
              canReadScans={canReadScans}
              assets={assetsQuery.data?.items ?? []}
            />
          </Tabs.Content>
        )}

        {isAdmin && (
          <Tabs.Content value="retention" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
            {(() => {
              const grouping = resolveRetentionVersionGrouping(retentionQuery.data, repo.format);
              const groupingLabel =
                grouping === 'maven_snapshot_build'
                  ? t('retention.groupingMavenSnapshot')
                  : grouping === 'oci_manifest_digest'
                    ? t('retention.groupingOciManifest')
                    : t('retention.groupingAsset');
              const keepUnitHint =
                grouping === 'maven_snapshot_build'
                  ? t('retention.keepUnitMaven')
                  : grouping === 'oci_manifest_digest'
                    ? t('retention.keepUnitOci')
                    : t('retention.keepUnitAsset');
              const runResult = runRetentionMut.data;
              const semantic = hasSemanticRetentionSummary(runResult) ? runResult.semantic : null;
              const deletedPaths = runResult?.deletedPaths ?? [];

              return (
                <div className="max-w-3xl space-y-5 px-6 py-5">
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div>
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                          {t('repoDetail.retentionTitle')}
                        </span>
                        <StatusBadge
                          tone={grouping === 'asset' ? 'neutral' : 'info'}
                          dot={false}
                          className="font-mono text-[10px]"
                        >
                          <Layers className="h-3 w-3" />
                          {grouping}
                        </StatusBadge>
                      </div>
                      {retentionQuery.data && (
                        <div className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                          {t('repoDetail.lastRun', { time: formatDate(retentionQuery.data.lastRunAt) })}
                        </div>
                      )}
                    </div>
                  </div>

                  {/* Dynamic Version Grouping & Keep-Last Unit Explanation */}
                  <div
                    className="flex items-start gap-2.5 rounded-lg border px-3.5 py-2.5 text-xs"
                    style={{
                      backgroundColor: grouping === 'asset' ? 'var(--bg-subtle)' : 'var(--status-info-bg)',
                      borderColor: grouping === 'asset' ? 'var(--border-subtle)' : 'var(--status-info-border)',
                      color: grouping === 'asset' ? 'var(--text-secondary)' : 'var(--status-info-text)',
                    }}
                  >
                    <Layers className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
                    <div className="space-y-0.5">
                      <div className="font-semibold">
                        {t('retention.groupingLabel')}: {groupingLabel}
                      </div>
                      <p className="text-[11px] leading-relaxed opacity-90">{keepUnitHint}</p>
                    </div>
                  </div>

                  <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                    <NumberInput
                      label={t('repoDetail.keepLast')}
                      value={keepLastVersions}
                      onChange={setKeepLastVersions}
                      min={0}
                      max={10000}
                    />
                    <NumberInput
                      label={t('repoDetail.maxAge')}
                      value={maxAgeDays}
                      onChange={setMaxAgeDays}
                      min={0}
                      max={3650}
                      unit="d"
                    />
                    <TextInput
                      label={t('repoDetail.pathPrefix')}
                      value={pathPrefix}
                      onChange={setPathPrefix}
                      placeholder="snapshots/"
                    />
                  </div>

                  <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
                    <TextInput
                      label={t('repoDetail.includeRegex')}
                      value={includeRegex}
                      onChange={setIncludeRegex}
                      placeholder=".*-SNAPSHOT\\..*"
                    />
                    <TextInput
                      label={t('repoDetail.excludeRegex')}
                      value={excludeRegex}
                      onChange={setExcludeRegex}
                      placeholder="^releases/.*"
                    />
                    <NumberInput
                      label={t('repoDetail.minSizeBytes')}
                      value={minSizeBytes}
                      onChange={setMinSizeBytes}
                      min={0}
                      max={10737418240}
                      step={1048576}
                      unit="B"
                    />
                  </div>

                  <AppSwitch
                    checked={retentionEnabled}
                    onCheckedChange={setRetentionEnabled}
                    label={t('repoDetail.enablePolicy')}
                  />

                  <div className="flex flex-wrap gap-2">
                    <Button variant="primary" disabled={saveRetentionMut.isPending} onClick={() => saveRetentionMut.mutate()}>
                      {saveRetentionMut.isPending ? t('common.saving') : t('common.save')}
                    </Button>
                    <Button variant="secondary" disabled={runRetentionMut.isPending} onClick={() => runRetentionMut.mutate(true)}>
                      {t('repoDetail.dryRun')}
                    </Button>
                    <Button variant="danger" disabled={runRetentionMut.isPending} onClick={() => setConfirmExecRetentionOpen(true)}>
                      {t('repoDetail.execCleanup')}
                    </Button>
                  </div>

                  {runResult && (
                    <div
                      className="space-y-3 rounded-lg border p-4"
                      style={{
                        backgroundColor: 'var(--bg-surface)',
                        borderColor: 'var(--border-strong)',
                      }}
                      data-testid="retention-run-result"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex items-center gap-2">
                          <span className="text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                            {runResult.dryRun
                              ? t('retention.semanticPreviewTitle')
                              : t('retention.semanticExecutedTitle')}
                          </span>
                          <StatusBadge tone={runResult.dryRun ? 'info' : 'warning'} dot={false}>
                            {runResult.dryRun ? t('platform.modeDryRun') : t('repoDetail.modeExecuted')}
                          </StatusBadge>
                        </div>
                        {semantic && semantic.protectedSharedLayers > 0 && (
                          <StatusBadge tone="success" className="text-[11px]">
                            <ShieldCheck className="h-3 w-3" />
                            {t('retention.protectedSharedBadge')} ({semantic.protectedSharedLayers})
                          </StatusBadge>
                        )}
                      </div>

                      {/* Prominent 3-Column Semantic Summary */}
                      {semantic && (
                        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                          <div
                            className="rounded-md border px-3.5 py-2.5"
                            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
                          >
                            <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {t('retention.retainedGroups')}
                            </div>
                            <div
                              className="tabular-nums mt-1 font-mono text-lg font-semibold"
                              style={{ color: 'var(--text-primary)' }}
                            >
                              {semantic.retainedGroups}
                            </div>
                          </div>

                          <div
                            className="rounded-md border px-3.5 py-2.5"
                            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
                          >
                            <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              {runResult.dryRun
                                ? t('retention.deletedGroupsPreview')
                                : t('retention.deletedGroupsExecuted')}
                            </div>
                            <div
                              className="tabular-nums mt-1 font-mono text-lg font-semibold"
                              style={{
                                color:
                                  semantic.deletedGroups > 0
                                    ? 'var(--status-warning-text)'
                                    : 'var(--text-primary)',
                              }}
                            >
                              {semantic.deletedGroups}
                            </div>
                          </div>

                          <div
                            className="rounded-md border px-3.5 py-2.5"
                            style={{
                              borderColor:
                                semantic.protectedSharedLayers > 0
                                  ? 'var(--status-success-border)'
                                  : 'var(--border-subtle)',
                              backgroundColor:
                                semantic.protectedSharedLayers > 0
                                  ? 'var(--status-success-bg)'
                                  : 'var(--bg-subtle)',
                            }}
                          >
                            <div
                              className="text-[11px]"
                              style={{
                                color:
                                  semantic.protectedSharedLayers > 0
                                    ? 'var(--status-success-text)'
                                    : 'var(--text-muted)',
                              }}
                            >
                              {t('retention.protectedSharedLayers')}
                            </div>
                            <div
                              className="tabular-nums mt-1 font-mono text-lg font-semibold"
                              style={{
                                color:
                                  semantic.protectedSharedLayers > 0
                                    ? 'var(--status-success-text)'
                                    : 'var(--text-primary)',
                              }}
                            >
                              {semantic.protectedSharedLayers}
                            </div>
                          </div>
                        </div>
                      )}

                      <div
                        className="rounded-md border px-3 py-2 text-xs"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-primary)',
                        }}
                      >
                        <div>
                          {t('repoDetail.retentionSummary', {
                            mode: runResult.dryRun
                              ? t('platform.modeDryRun')
                              : t('repoDetail.modeExecuted'),
                            evaluated: runResult.evaluatedCount,
                            deleted: runResult.deletedAssets,
                            bytes: formatBytes(runResult.reclaimedBytes),
                          })}
                        </div>
                        <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {t('retention.gcReclaimNote')}
                        </div>
                      </div>

                      {deletedPaths.length > 0 && (
                        <div className="space-y-1">
                          <div className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                            {t('retention.affectedPaths', { count: deletedPaths.length })}
                          </div>
                          <div
                            className="max-h-36 space-y-1 overflow-y-auto rounded border p-2 font-mono text-[11px]"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-code)',
                              color: 'var(--text-code)',
                            }}
                          >
                            {deletedPaths.slice(0, 20).map((p) => (
                              <div key={p} className="truncate">
                                {p}
                              </div>
                            ))}
                          </div>
                        </div>
                      )}
                    </div>
                  )}
                </div>
              );
            })()}
          </Tabs.Content>
        )}

        {canRepoAdmin && (
          <Tabs.Content value="settings" className="min-h-0 flex-1 divide-y overflow-y-auto data-[state=inactive]:hidden" style={{ borderColor: 'var(--border-subtle)' }}>
            <div className="max-w-xl divide-y px-6 py-2" style={{ borderColor: 'var(--border-subtle)' }}>
              <div className="py-4" style={{ borderColor: 'var(--border-subtle)' }}>
                <AppSwitch
                  checked={repo.anonymousRead}
                  disabled={updateSettingsMut.isPending}
                  onCheckedChange={(checked) => updateSettingsMut.mutate({ anonymousRead: checked })}
                  label={t('repos.fieldAnon')}
                  description={t('repos.fieldAnonHint')}
                />
              </div>
              <div className="py-4" style={{ borderColor: 'var(--border-subtle)' }}>
                <AppSwitch
                  checked={repo.online}
                  disabled={updateSettingsMut.isPending}
                  onCheckedChange={(checked) => updateSettingsMut.mutate({ online: checked })}
                  label={t('repoDetail.onlineLabel')}
                  description={t('repoDetail.onlineHint')}
                />
              </div>
            </div>

            {/* Hosted Repository Write Policy */}
            {repo.type === 'hosted' && (
              <section className="max-w-3xl space-y-4 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div>
                    <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                      <ShieldCheck className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                      {t('writePolicy.sectionTitle')}
                    </div>
                    <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('writePolicy.sectionHint')}
                    </p>
                  </div>
                  <WritePolicyBadge policy={repo.writePolicy} showDefault />
                </div>

                <WritePolicySelector
                  value={writePolicy}
                  onChange={setWritePolicy}
                  disabled={updateSettingsMut.isPending}
                  label=""
                />

                <div className="flex items-center gap-3">
                  <Button
                    type="button"
                    variant="primary"
                    disabled={writePolicy === repo.writePolicy || updateSettingsMut.isPending}
                    onClick={() => {
                      const nextPolicy = buildUpdateRepositoryWritePolicy(repo.type, repo.writePolicy, writePolicy);
                      if (!nextPolicy) return;
                      const risk = getWritePolicyChangeRisk(repo.writePolicy, nextPolicy);
                      if (risk) {
                        setPendingWritePolicyRisk({ risk, next: nextPolicy });
                        return;
                      }
                      setWritePolicySaved(false);
                      updateSettingsMut.mutate(
                        { writePolicy: nextPolicy },
                        {
                          onSuccess: () => {
                            setWritePolicySaved(true);
                            setTimeout(() => setWritePolicySaved(false), 2500);
                          },
                        },
                      );
                    }}
                  >
                    {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
                  </Button>
                  {writePolicySaved && (
                    <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                      <Check className="h-3.5 w-3.5" />
                      {t('writePolicy.saved')}
                    </span>
                  )}
                </div>
              </section>
            )}

            {/* Group Member Resolution Priority (Nested Groups Supported) */}
            {repo.type === 'group' && (
              <section className="max-w-2xl space-y-4 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div>
                  <div className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {t('repos.fieldMembers')}
                  </div>
                  <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                    {t('repoDetail.groupOrderHint')}
                  </p>
                  <p className="mt-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {t('repos.nestedGroupHint')}
                  </p>
                </div>
                <GroupMemberOrderEditor
                  eligibleMembers={(formatReposQuery.data?.items ?? []).filter(
                    (r) => r.id !== repo.id,
                  )}
                  memberIds={groupMembers}
                  onChange={(next) => {
                    setGroupMembers(next);
                    setGroupError('');
                  }}
                  disabled={updateSettingsMut.isPending}
                />
                {groupError && (
                  <div
                    role="alert"
                    className="rounded-md border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--status-danger-bg)',
                      borderColor: 'var(--status-danger-border)',
                      color: 'var(--status-danger-text)',
                    }}
                  >
                    {groupError}
                  </div>
                )}
                <div className="flex items-center gap-3">
                  <Button
                    type="button"
                    variant="primary"
                    disabled={updateSettingsMut.isPending}
                    onClick={() => {
                      setGroupSaved(false);
                      setGroupError('');
                      updateSettingsMut.mutate(
                        { memberIds: groupMembers },
                        {
                          onSuccess: () => {
                            setGroupSaved(true);
                            setTimeout(() => setGroupSaved(false), 2400);
                          },
                          onError: (err) => {
                            setGroupError(err.message);
                          },
                        },
                      );
                    }}
                  >
                    {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
                  </Button>
                  {groupSaved && (
                    <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                      <Check className="h-3.5 w-3.5" />
                      {t('repoDetail.groupSaved')}
                    </span>
                  )}
                </div>
              </section>
            )}

            {/* Format-Specific Advanced Settings (RPM / APT / OHPM) */}
            {isM4AdvancedConfigFormat(repo.format) && (
              <FormatAdvancedConfigSection
                repo={repo}
                isAdmin={isAdmin}
                users={usersQuery.data?.items ?? []}
                saving={updateSettingsMut.isPending}
                onSave={(formatConfig, onDone) => {
                  updateSettingsMut.mutate(
                    { formatConfig },
                    {
                      onSuccess: onDone,
                    },
                  );
                }}
              />
            )}

            {/* Proxy Progressive Streaming Download (Single-Field Dirty PATCH) */}
            {repo.type === 'proxy' && repo.upstream && (
              <section
                className="max-w-3xl space-y-3 px-6 py-5"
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
              <section className="max-w-3xl space-y-4 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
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

            {/* Storage Capacity Quota */}
            {repo.type !== 'group' && (
              <section className="max-w-3xl space-y-4 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div>
                  <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                    <HardDrive className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                    {t('repoDetail.quotaTitle')}
                  </div>
                  <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                    {t('repoDetail.quotaHint')}
                  </p>
                </div>

                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    setQuotaSaved(false);
                    updateSettingsMut.mutate(
                      {
                        quotaBytes: quotaMiB > 0 ? quotaMiB * 1024 * 1024 : 0,
                        quotaWarnPercent,
                      },
                      {
                        onSuccess: () => {
                          setQuotaSaved(true);
                          setTimeout(() => setQuotaSaved(false), 2500);
                        },
                      },
                    );
                  }}
                  className="space-y-4"
                >
                  <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                    <NumberInput
                      label={t('repos.fieldQuotaMiB')}
                      value={quotaMiB}
                      onChange={setQuotaMiB}
                      min={0}
                      max={10485760}
                      step={256}
                      unit="MiB"
                    />
                    <NumberInput
                      label={t('repos.fieldQuotaWarn')}
                      value={quotaWarnPercent}
                      onChange={setQuotaWarnPercent}
                      min={0}
                      max={100}
                      step={5}
                      unit="%"
                    />
                  </div>
                  <div className="flex items-center gap-3">
                    <Button type="submit" variant="primary" disabled={updateSettingsMut.isPending}>
                      {updateSettingsMut.isPending ? t('common.saving') : t('common.save')}
                    </Button>
                    {quotaSaved && (
                      <span className="inline-flex items-center gap-1 text-xs" style={{ color: 'var(--status-success-text)' }}>
                        <Check className="h-3.5 w-3.5" />
                        {t('repoDetail.quotaSaved')}
                      </span>
                    )}
                  </div>
                </form>
              </section>
            )}

            {/* Metadata Index Maintenance */}
            {isAdmin && repo.type === 'hosted' && (
              <section className="max-w-3xl space-y-3 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div>
                    <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                      <RefreshCw className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                      {t('repoDetail.reindexTitle')}
                    </div>
                    <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('repoDetail.reindexHint')}
                    </p>
                  </div>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={reindexMut.isPending}
                    onClick={() => reindexMut.mutate()}
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${reindexMut.isPending ? 'animate-spin' : ''}`} />
                    {t('repoDetail.reindexBtn')}
                  </Button>
                </div>
                {reindexJobId && (
                  <div
                    className="flex items-center justify-between rounded-md border px-3 py-2 text-xs"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-primary)',
                    }}
                  >
                    <span>
                      {t('repoDetail.reindexQueued')}: <span className="font-mono">{reindexJobId.slice(0, 8)}</span>
                    </span>
                    <Link to="/jobs" className="font-medium hover:underline" style={{ color: 'var(--accent-text)' }}>
                      {t('repoDetail.reindexViewJobs')}
                    </Link>
                  </div>
                )}
              </section>
            )}

            {/* Repository RBAC Grants */}
            <section className="max-w-4xl space-y-4 px-6 py-5" style={{ borderColor: 'var(--border-subtle)' }}>
              <div>
                <div className="flex items-center gap-1.5 text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
                  <Shield className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                  {t('repoDetail.grantsTitle')}
                </div>
                <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('repoDetail.grantsHint')}
                </p>
              </div>

              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!grantTargetId.trim()) return;
                  upsertGrantMut.mutate();
                }}
                className="space-y-2.5"
              >
                <div className="grid grid-cols-1 items-end gap-2.5 sm:grid-cols-12">
                  <AppSelect
                    label={t('repoDetail.grantsSubjectType')}
                    value={grantSubjectType}
                    onValueChange={(v) => {
                      if (v === 'user' || v === 'team') {
                        setGrantSubjectType(v);
                        setGrantTargetId('');
                      }
                    }}
                    options={[
                      { value: 'user', label: t('repoDetail.grantsTypeUser') },
                      { value: 'team', label: t('repoDetail.grantsTypeTeam') },
                    ]}
                    className="sm:col-span-2"
                  />
                  {isAdmin ? (
                    <AppSelect
                      searchable
                      label={grantSubjectType === 'team' ? t('repoDetail.grantsTeam') : t('repoDetail.grantsUser')}
                      value={grantTargetId}
                      onValueChange={setGrantTargetId}
                      placeholder={
                        grantSubjectType === 'team'
                          ? t('repoDetail.grantsSelectTeam')
                          : t('repoDetail.grantsSelectUser')
                      }
                      options={
                        grantSubjectType === 'team'
                          ? (teamsQuery.data?.items ?? []).map((team) => ({
                              value: team.id,
                              label: team.name,
                              description: `${team.role.toUpperCase()} · ${team.memberCount}`,
                            }))
                          : (usersQuery.data?.items ?? []).map((u) => ({
                              value: u.id,
                              label: u.username,
                              description: u.displayName || u.role,
                            }))
                      }
                      className="sm:col-span-3"
                    />
                  ) : (
                    <TextInput
                      label={grantSubjectType === 'team' ? t('repoDetail.grantsTeam') : t('repoDetail.grantsUser')}
                      value={grantTargetId}
                      onChange={setGrantTargetId}
                      placeholder={t('repoDetail.grantsTargetIdPlaceholder')}
                      className="sm:col-span-3"
                    />
                  )}
                  <AppSelect
                    label={t('repoDetail.grantsPermission')}
                    value={grantPermission}
                    onValueChange={(v) => {
                      if (v === 'read' || v === 'write' || v === 'admin') {
                        setGrantPermission(v);
                        if (v === 'admin') {
                          setGrantPathPrefix('');
                          setGrantSelectorId('__none__');
                        }
                      }
                    }}
                    options={[
                      { value: 'read', label: t('repoDetail.grantsPermRead') },
                      { value: 'write', label: t('repoDetail.grantsPermWrite') },
                      { value: 'admin', label: t('repoDetail.grantsPermAdmin') },
                    ]}
                    className="sm:col-span-2"
                  />
                  <TextInput
                    label={t('repoDetail.grantsScope')}
                    value={grantPathPrefix}
                    onChange={setGrantPathPrefix}
                    disabled={grantPermission === 'admin'}
                    placeholder={
                      grantPermission === 'admin'
                        ? t('repoDetail.grantsScopeAdminNote')
                        : t('repoDetail.grantsScopePlaceholder')
                    }
                    className="sm:col-span-3"
                  />
                  <div className="sm:col-span-2">
                    <Button
                      type="submit"
                      variant="primary"
                      disabled={!grantTargetId.trim() || upsertGrantMut.isPending}
                      className="w-full"
                    >
                      {upsertGrantMut.isPending ? t('common.saving') : t('repoDetail.grantsAdd')}
                    </Button>
                  </div>
                </div>

                {/* Optional Content Selector binding (read / write only) */}
                <div className="grid grid-cols-1 items-center gap-2.5 sm:grid-cols-12">
                  <div className="sm:col-span-5">
                    {canManageSelectors && !contentSelectorsQuery.isError ? (
                      <AppSelect
                        searchable
                        label={t('repoDetail.grantsSelector')}
                        value={grantSelectorId}
                        disabled={grantPermission === 'admin'}
                        onValueChange={setGrantSelectorId}
                        options={[
                          { value: '__none__', label: t('repoDetail.grantsSelectorNone') },
                          ...(contentSelectorsQuery.data?.items ?? []).map((sel) => ({
                            value: sel.id,
                            label: sel.name,
                            description: sel.expression,
                          })),
                        ]}
                      />
                    ) : (
                      <TextInput
                        label={t('repoDetail.grantsSelector')}
                        value={grantSelectorId === '__none__' ? '' : grantSelectorId}
                        disabled={grantPermission === 'admin'}
                        onChange={(val) => setGrantSelectorId(val.trim() || '__none__')}
                        placeholder={
                          grantPermission === 'admin'
                            ? t('repoDetail.grantsScopeAdminNote')
                            : t('repoDetail.grantsSelectorPlaceholder')
                        }
                      />
                    )}
                  </div>
                  {grantPermission !== 'admin' &&
                    grantPathPrefix.trim() !== '' &&
                    grantSelectorId !== '__none__' && (
                      <div
                        className="flex items-start gap-1.5 rounded-md border px-2.5 py-2 text-[11px] sm:col-span-7 sm:mt-5"
                        style={{
                          backgroundColor: 'var(--status-info-bg)',
                          borderColor: 'var(--status-info-border)',
                          color: 'var(--status-info-text)',
                        }}
                      >
                        <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                        <span>{t('repoDetail.grantsBothScopeNote')}</span>
                      </div>
                    )}
                </div>
              </form>

              {upsertGrantMut.isError && (
                <div
                  className="rounded-md border px-2.5 py-2 text-xs"
                  style={{
                    borderColor: 'var(--status-danger-border)',
                    backgroundColor: 'var(--status-danger-bg)',
                    color: 'var(--status-danger-text)',
                  }}
                >
                  {upsertGrantMut.error.message}
                </div>
              )}

              <div className="overflow-hidden rounded-lg border" style={{ borderColor: 'var(--border-subtle)' }}>
                <table className="w-full text-left text-xs">
                  <thead
                    className="border-b text-[11px] font-medium uppercase tracking-wider"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-muted)',
                    }}
                  >
                    <tr>
                      <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColUser')}</th>
                      <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColScope')}</th>
                      <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColPermission')}</th>
                      <th className="whitespace-nowrap px-4 py-2">{t('repoDetail.grantsColGrantedAt')}</th>
                      <th className="whitespace-nowrap px-4 py-2 text-right">{t('repos.colActions')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                    {(grantsQuery.data?.items ?? []).length === 0 ? (
                      <tr>
                        <td colSpan={5} className="px-4 py-6 text-center" style={{ color: 'var(--text-muted)' }}>
                          {t('repoDetail.grantsEmpty')}
                        </td>
                      </tr>
                    ) : (
                      (grantsQuery.data?.items ?? []).map((g) => {
                        const isTeamGrant = Boolean(g.teamId);
                        const team = g.teamId ? teamById.get(g.teamId) : undefined;
                        const user = g.userId ? userById.get(g.userId) : undefined;
                        const permDot =
                          g.permission === 'admin'
                            ? 'var(--accent)'
                            : g.permission === 'write'
                              ? 'var(--status-warning-base)'
                              : 'var(--status-success-base)';
                        return (
                          <tr key={g.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                            <td className="px-4 py-2.5">
                              <div className="flex items-center gap-2">
                                <span
                                  className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded border px-1.5 py-0.5 text-[10px] font-medium uppercase"
                                  style={{
                                    backgroundColor: 'var(--bg-subtle)',
                                    borderColor: 'var(--border-subtle)',
                                    color: 'var(--text-muted)',
                                  }}
                                >
                                  {isTeamGrant ? (
                                    <Users className="h-2.5 w-2.5" />
                                  ) : (
                                    <UserIcon className="h-2.5 w-2.5" />
                                  )}
                                  {isTeamGrant
                                    ? t('repoDetail.grantsTypeTeam')
                                    : t('repoDetail.grantsTypeUser')}
                                </span>
                                <div className="min-w-0">
                                  <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                                    {isTeamGrant
                                      ? (team?.name ?? g.teamId)
                                      : (user?.username ?? g.userId)}
                                  </div>
                                  {!isTeamGrant && user?.displayName && (
                                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                      {user.displayName}
                                    </div>
                                  )}
                                  {isTeamGrant && team?.description && (
                                    <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                      {team.description}
                                    </div>
                                  )}
                                </div>
                              </div>
                            </td>
                            <td className="px-4 py-2.5">
                              {g.pathPrefix || g.selectorId ? (
                                <div className="flex flex-wrap items-center gap-1.5">
                                  {g.pathPrefix && (
                                    <code
                                      className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
                                      style={{
                                        backgroundColor: 'var(--bg-subtle)',
                                        borderColor: 'var(--border-subtle)',
                                        color: 'var(--text-primary)',
                                      }}
                                    >
                                      {g.pathPrefix}
                                    </code>
                                  )}
                                  {g.selectorId && (
                                    <span
                                      title={selectorById.get(g.selectorId)?.expression ?? g.selectorId}
                                      className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-medium"
                                      style={{
                                        backgroundColor: 'var(--status-info-bg)',
                                        borderColor: 'var(--status-info-border)',
                                        color: 'var(--status-info-text)',
                                      }}
                                    >
                                      <Filter className="h-2.5 w-2.5 shrink-0" />
                                      <span>
                                        {selectorById.get(g.selectorId)?.name ??
                                          `${t('repoDetail.grantsSelectorBadge')}:${g.selectorId.slice(0, 8)}`}
                                      </span>
                                    </span>
                                  )}
                                </div>
                              ) : (
                                <span style={{ color: 'var(--text-muted)' }}>
                                  {t('repoDetail.grantsScopeWhole')}
                                </span>
                              )}
                            </td>
                            <td className="px-4 py-2.5">
                              <span
                                className="inline-flex items-center gap-1.5 font-medium uppercase"
                                style={{ color: 'var(--text-secondary)' }}
                              >
                                <span
                                  className="h-1.5 w-1.5 rounded-full"
                                  style={{ backgroundColor: permDot }}
                                />
                                {g.permission}
                              </span>
                            </td>
                            <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                              {formatDate(g.createdAt)}
                            </td>
                            <td className="px-4 py-2.5 text-right">
                              <button
                                type="button"
                                disabled={deleteGrantMut.isPending}
                                onClick={() =>
                                  setPendingDeleteGrant({
                                    id: g.id,
                                    label: isTeamGrant
                                      ? (team?.name ?? g.teamId ?? g.id)
                                      : (user?.username ?? g.userId ?? g.id),
                                  })
                                }
                                className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)] disabled:opacity-45"
                                style={{ color: 'var(--text-muted)' }}
                                title={t('common.delete')}
                                aria-label={t('common.delete')}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </button>
                            </td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </section>
          </Tabs.Content>
        )}
      </Tabs.Root>

      <ConfirmDialog
        open={Boolean(pendingWritePolicyRisk)}
        onOpenChange={(open) => {
          if (!open) setPendingWritePolicyRisk(null);
        }}
        title={
          pendingWritePolicyRisk?.risk === 'block_writes'
            ? t('confirm.writePolicyDenyTitle')
            : t('confirm.writePolicyRelaxTitle')
        }
        description={
          pendingWritePolicyRisk?.risk === 'block_writes'
            ? t('confirm.writePolicyDenyDesc')
            : t('confirm.writePolicyRelaxDesc')
        }
        impact={
          pendingWritePolicyRisk?.risk === 'block_writes'
            ? t('confirm.writePolicyDenyImpact')
            : t('confirm.writePolicyRelaxImpact')
        }
        targetName={`${repo.name} (${repo.writePolicy} → ${pendingWritePolicyRisk?.next ?? ''})`}
        confirmLabel={t('confirm.writePolicyApply')}
        variant="warning"
        loading={updateSettingsMut.isPending}
        onConfirm={() => {
          if (!pendingWritePolicyRisk) return;
          const next = pendingWritePolicyRisk.next;
          setWritePolicySaved(false);
          updateSettingsMut.mutate(
            { writePolicy: next },
            {
              onSuccess: () => {
                setPendingWritePolicyRisk(null);
                setWritePolicySaved(true);
                setTimeout(() => setWritePolicySaved(false), 2500);
              },
              onError: () => {
                setPendingWritePolicyRisk(null);
              },
            },
          );
        }}
      />

      <ConfirmDialog
        open={confirmPromoteOpen}
        onOpenChange={setConfirmPromoteOpen}
        title={t('confirm.promoteRepoTitle')}
        description={t('confirm.promoteRepoDesc')}
        impact={t('confirm.promoteRepoImpact')}
        targetName={repo.name}
        confirmCheckboxLabel={t('confirm.irreversibleAck')}
        confirmLabel={t('repoDetail.promote')}
        variant="warning"
        loading={promoteMut.isPending}
        onConfirm={() => promoteMut.mutate()}
      />

      <ConfirmDialog
        open={confirmExecRetentionOpen}
        onOpenChange={setConfirmExecRetentionOpen}
        title={t('confirm.execRetentionTitle')}
        description={t('confirm.execRetentionDesc')}
        impact={t('confirm.execRetentionImpact')}
        targetName={repo.name}
        confirmCheckboxLabel={t('confirm.irreversibleAck')}
        confirmLabel={t('repoDetail.execCleanup')}
        loading={runRetentionMut.isPending}
        onConfirm={() => runRetentionMut.mutate(false)}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteAsset)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteAsset(null);
        }}
        title={t('confirm.deleteAssetTitle')}
        description={t('confirm.deleteAssetDesc')}
        targetName={pendingDeleteAsset ?? undefined}
        confirmLabel={t('common.delete')}
        loading={deleteAssetMut.isPending}
        onConfirm={() => {
          if (pendingDeleteAsset) deleteAssetMut.mutate(pendingDeleteAsset);
        }}
      />

      <ConfirmDialog
        open={Boolean(pendingDeleteGrant)}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteGrant(null);
        }}
        title={t('confirm.deleteGrantTitle')}
        description={t('confirm.deleteGrantDesc')}
        targetName={pendingDeleteGrant?.label}
        confirmLabel={t('common.delete')}
        loading={deleteGrantMut.isPending}
        onConfirm={() => {
          if (pendingDeleteGrant) deleteGrantMut.mutate(pendingDeleteGrant.id);
        }}
      />
    </div>
  );
}
