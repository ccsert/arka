import { repositoryAssetPage } from '../lib/repositoryQueries';
import { useEffect, useMemo, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowLeft, ArrowUpRight } from 'lucide-react';
import {
  deleteRepositoryAsset,
  getRepository,
  listAssetSignatures,
  listFormats,
  listRepositoryScans,
  promoteRepository,
} from '../client/sdk.gen';
import type { VulnerabilityScan } from '../client/types.gen';
import { RepositoryBrowser } from '../components/RepositoryBrowser';
import { RepositorySecurityTab } from '../components/RepositorySecurityTab';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { ErrorState } from '../components/ui/ErrorState';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { StatusBadge } from '../components/ui/StatusBadge';
import { useToast } from '../components/ui/Toast';
import { WritePolicyBadge } from '../components/ui/WritePolicyBadge';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useBreadcrumbDetail } from '../lib/breadcrumb';
import { useI18n } from '../lib/i18n';
import { hasCapability, hasRepoAction, isPlatformAdmin } from '../lib/m2Payloads';
import { canShowDirectoryDeleteEntry } from '../lib/m3Payloads';

import { RepositoryRetentionTab } from './repositories/RepositoryRetentionTab';
import { RepositorySettingsTab } from './repositories/RepositorySettingsTab';
import { RepositorySnippetsTab } from './repositories/RepositorySnippetsTab';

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
  const [pendingDeleteAsset, setPendingDeleteAsset] = useState<string | null>(null);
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

        <RepositorySnippetsTab id={id} active={tab === 'snippets'} />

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

        {isAdmin && <RepositoryRetentionTab repo={repo} active={tab === 'retention'} />}
        {canRepoAdmin && (
          <RepositorySettingsTab
            repo={repo}
            active={tab === 'settings'}
            isAdmin={isAdmin}
            canManageRouting={canManageRouting}
            canManageSelectors={canManageSelectors}
          />
        )}
      </Tabs.Root>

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

    </div>
  );
}
