import { retentionInputsChanged } from '../lib/retentionRevision';
import { repositoryAssetPage } from '../lib/repositoryQueries';
import { Suspense, lazy, useEffect, useRef, useState, type ComponentType, type LazyExoticComponent, type ReactNode } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArchiveRestore, ArrowLeft, ArrowUpRight } from 'lucide-react';
import {
  deleteRepositoryAsset,
  getAssetDeleteImpact,
  getRepository,
  listFormats,
  promoteRepository,
} from '../client/sdk.gen';
import { RepositoryBrowser } from '../components/RepositoryBrowser';
import { AppErrorBoundary } from '../components/ui/AppErrorBoundary';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { AssetDeleteSummary } from '../components/AssetDeleteSummary';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { RepositoryClientEndpoint } from '../components/RepositoryClientEndpoint';
import { ErrorState } from '../components/ui/ErrorState';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { RouteFallback } from '../components/ui/RouteFallback';
import { StatusBadge } from '../components/ui/StatusBadge';
import { useToast } from '../components/ui/Toast';
import { WritePolicyBadge } from '../components/ui/WritePolicyBadge';
import { ApiError, formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useBreadcrumbDetail } from '../lib/breadcrumb';
import { useI18n } from '../lib/i18n';
import { hasCapability, hasRepoAction, isPlatformAdmin } from '../lib/m2Payloads';
import { canShowDirectoryDeleteEntry } from '../lib/m3Payloads';

import { RepositoryDirectory } from './repositories/RepositoryDirectory';
import { RepositorySnippetsTab } from './repositories/RepositorySnippetsTab';

const loadSecurityTab = () =>
  import('../components/RepositorySecurityTab').then((module) => ({ default: module.RepositorySecurityTab }));
const loadRetentionTab = () =>
  import('./repositories/RepositoryRetentionTab').then((module) => ({ default: module.RepositoryRetentionTab }));
const loadSettingsTab = () =>
  import('./repositories/RepositorySettingsTab').then((module) => ({ default: module.RepositorySettingsTab }));

function LazyRepositoryTab<Props>({
  value, active, load, children,
}: {
  value: string;
  active: boolean;
  load: () => Promise<{ default: ComponentType<Props> }>;
  children: (Panel: LazyExoticComponent<ComponentType<Props>>) => ReactNode;
}) {
  const { t } = useI18n();
  const [Panel, setPanel] = useState(() => lazy(load));

  return (
    <AppErrorBoundary fallback={(reset) => active ? (
      <Tabs.Content value={value}>
        <div role="alert">
          <ErrorState
            compact
            error={t('error.repositoryTabDescription')}
            onRetry={() => {
              setPanel(() => lazy(load));
              reset();
            }}
            onReload={() => window.location.reload()}
          />
        </div>
      </Tabs.Content>
    ) : null}>
      <Suspense fallback={active ? <Tabs.Content value={value}><RouteFallback /></Tabs.Content> : null}>
        {children(Panel)}
      </Suspense>
    </AppErrorBoundary>
  );
}

type AssetDeleteTarget = { repoId: string; path: string };

export function RepositoryDetailPage({ publicMode = false }: { publicMode?: boolean }) {
  const { id = '' } = useParams();
  return <RepositoryDetail key={`${publicMode}:${id}`} id={id} publicMode={publicMode} />;
}

function RepositoryDetail({ id, publicMode }: { id: string; publicMode: boolean }) {
  const [searchParams, setSearchParams] = useSearchParams();
  const latestURL = useRef(searchParams);
  latestURL.current = searchParams;
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();

  const [visitedTabs, setVisitedTabs] = useState<ReadonlySet<string>>(() => new Set());

  const isAdmin = !publicMode && isPlatformAdmin(principal);
  const canManageRouting = !publicMode && hasCapability(principal, 'routing:manage');
  const canManageSelectors = !publicMode && hasCapability(principal, 'selector:manage');
  const canManageWaivers = !publicMode && hasCapability(principal, 'security:waiver:manage');

  const [confirmPromoteOpen, setConfirmPromoteOpen] = useState(false);
  const [pendingDeleteAsset, setPendingDeleteAsset] = useState<AssetDeleteTarget | null>(null);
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

  const groupDirectory = repoQuery.data?.type === 'group' && repoQuery.data.format !== 'oci';
  const uploadRequested = searchParams.get('action') === 'upload';
  const initialUploadOpen = uploadRequested && repoQuery.data?.format !== 'oci';
  const requestedTab = searchParams.get('tab') ?? (uploadRequested && !initialUploadOpen ? 'snippets' : null);
  const defaultTab = groupDirectory && !requestedTab && !searchParams.has('view') && !searchParams.has('path')
    ? 'html' : 'assets';
  const tab = requestedTab === 'html' || requestedTab === 'snippets' ||
    (requestedTab === 'security' && canViewSecurity) ||
    (requestedTab === 'retention' && isAdmin) ||
    (requestedTab === 'settings' && canRepoAdmin) ? requestedTab : defaultTab;

  useEffect(() => {
    if ((tab === 'settings' && canRepoAdmin) || (tab === 'retention' && isAdmin)) {
      setVisitedTabs((current) => current.has(tab) ? current : new Set([...current, tab]));
    }
  }, [tab, canRepoAdmin, isAdmin]);

  const handleTabChange = (nextTab: string) => {
    const next = new URLSearchParams(searchParams);
    if (nextTab === 'assets' && !groupDirectory) next.delete('tab');
    else next.set('tab', nextTab);
    next.delete('action');
    next.delete('report');
    next.delete('catalog');
    next.delete('historyName');
    next.delete('preview');
    if (nextTab === 'html') {
      const path = next.get('path') ?? '';
      if (path.includes('/')) next.set('dir', path.slice(0, path.lastIndexOf('/') + 1));
      next.delete('path');
      next.delete('view');
      next.delete('licenseRepo');
    } else {
      next.delete('dir');
    }
    setSearchParams(next, { replace: true });
  };

  const ociImagesView = repoQuery.data?.format === 'oci' && (!searchParams.get('view') || searchParams.get('view') === 'images');
  const needAssetsPage =
    Boolean(id) &&
    Boolean(repoQuery.data) &&
    repoQuery.data?.type !== 'group' &&
    ((tab === 'assets' && !ociImagesView) || (tab === 'security' && (isAdmin || canRepoWrite)));

  const assetsQuery = useQuery({
    ...repositoryAssetPage(id),
    enabled: needAssetsPage,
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

  const deleteImpact = useQuery({
    queryKey: ['asset-delete-impact', principal?.userId, id, pendingDeleteAsset?.path],
    enabled: !!pendingDeleteAsset && pendingDeleteAsset.repoId === id, gcTime: 0, staleTime: Infinity, retry: false,
    queryFn: async ({ signal }) => {
      const path = pendingDeleteAsset!.path;
      const impact = unwrap(await getAssetDeleteImpact({ path: { id }, query: { path }, signal }));
      if (impact.path !== path || !/^[a-f0-9]{64}$/.test(impact.sha256)) throw new Error(t('impact.invalid'));
      return impact;
    },
  });
  const deleteAssetMut = useMutation({
    mutationFn: async ({ target, expectedSha256, recoveryDays }: { target: AssetDeleteTarget; expectedSha256: string; recoveryDays?: number }) =>
      unwrapVoid(await deleteRepositoryAsset({ path: { id: target.repoId }, query: { path: target.path, expectedSha256, ...(recoveryDays ? { recoveryDays } : {}) } })),
    onSuccess: (_result, { target, recoveryDays }) => {
      setPendingDeleteAsset((current) => current === target ? null : current);
      toast.success(recoveryDays ? t('recovery.moved', { days: recoveryDays }) : t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repositories'] });
      retentionInputsChanged(qc, target.repoId);
      void qc.invalidateQueries({ queryKey: ['repository', target.repoId] });
      void qc.invalidateQueries({ queryKey: ['search'] });
      const name = repoQuery.data?.name;
      if (repoQuery.data?.format === 'oci' && name) {
        void qc.invalidateQueries({ queryKey: ['oci-tags', name] });
        void qc.invalidateQueries({ queryKey: ['oci-images', name] });
      }
      if (mounted.current && latestURL.current.get('path') === target.path) {
        const next = new URLSearchParams(latestURL.current);
        next.delete('path');
        next.delete('licenseRepo');
        setSearchParams(next, { replace: true });
      }
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) toast.error(t('impact.moved'));
      else toast.apiError(err);
    },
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
    return <RouteFallback />;
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      {/* Compact single-strip repository header */}
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2.5 px-4 pt-3 pb-1 md:px-6">
        <div className="flex min-w-0 items-start gap-2.5 md:items-center">
          <Link
            to={publicMode ? '/public' : '/repositories'}
            className="inline-flex shrink-0 items-center gap-1 rounded p-1 text-xs transition-colors hover:bg-[var(--bg-hover)]"
            style={{ color: 'var(--text-muted)' }}
            title={publicMode ? t('nav.publicBrowse') : t('repos.title')}
            aria-label={publicMode ? t('nav.publicBrowse') : t('repos.title')}
          >
            <ArrowLeft className="h-3.5 w-3.5" />
          </Link>
          <span className="hidden shrink-0 sm:inline-flex"><FormatIcon format={repo.format} size="md" framed /></span>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <h1
                className="break-all text-[18px] leading-7 font-semibold tracking-tight"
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
              {repo.online && repo.usageRestricted && <StatusBadge tone="neutral">{t('repos.partial')}</StatusBadge>}
              {repo.type === 'hosted' && <WritePolicyBadge policy={repo.writePolicy} />}
              {repo.type === 'proxy' && repo.proxyPolicy?.outboundBlocked && (
                <StatusBadge tone="warning">
                  {t('proxyPolicy.outboundBlockedBadge')}
                </StatusBadge>
              )}
            </div>

            <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
              <RepositoryClientEndpoint repo={repo} publicMode={publicMode} />

              {!repo.usageRestricted && repo.quotaBytes > 0 && (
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

        {isAdmin && tab === 'assets' && repo.type === 'hosted' &&
          formatsQuery.data?.items?.some((f) => f.name === repo.format && f.capabilities.retentionRecovery) && (
          <Button size="sm" variant="secondary" onClick={() => {
            const next = new URLSearchParams(searchParams);
            next.set('tab', 'retention');
            next.set('history', 'bin');
            setSearchParams(next);
          }}>
            <ArchiveRestore className="size-4" />{t('recovery.bin')}
          </Button>
        )}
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
            {t('repoDetail.tabAssets')}{repo.format !== 'oci' && repo.type !== 'group' && assetsQuery.isEnabled && assetsQuery.data && ` (${assetsQuery.data.total})`}
          </AppTabTrigger>
          <AppTabTrigger value="html">{t('directory.title')}</AppTabTrigger>
          <AppTabTrigger value="snippets">{t('repoDetail.tabSnippets')}</AppTabTrigger>
          {canViewSecurity && (
            <AppTabTrigger value="security">{t('repoDetail.tabSecurity')}</AppTabTrigger>
          )}
          {isAdmin && <AppTabTrigger value="retention">{t('repoDetail.tabRetention')}</AppTabTrigger>}
          {canRepoAdmin && <AppTabTrigger value="settings">{t('repoDetail.tabSettings')}</AppTabTrigger>}
        </AppTabsList>

        <Tabs.Content value="assets" className="min-h-0 flex-1 data-[state=inactive]:hidden">
          {groupDirectory ? (
            <div className="space-y-3 px-6 py-5 text-sm text-[var(--text-secondary)]">
              <p>{t('directory.group')}</p>
              <Button variant="secondary" onClick={() => handleTabChange('html')}>{t('directory.openGroup')}</Button>
            </div>
          ) : <RepositoryBrowser
            key={repo.id}
            repo={repo}
            totalAssetCount={assetsQuery.data?.total ?? (repo.usageRestricted ? undefined : repo.assetCount)}
            canWrite={canRepoWrite}
            canExplainRetention={isAdmin && repo.type === 'hosted'}
            canDirectoryDelete={canDirectoryDelete}
            initialUploadOpen={initialUploadOpen}
            showAssetEvidence={
              tab === 'assets' && !publicMode && Boolean(principal?.authenticated) && hasRepoAction(repo, 'read')
            }
            onDeleteAsset={(path) => { deleteAssetMut.reset(); setPendingDeleteAsset({ repoId: id, path }); }}
            deletingAsset={deleteAssetMut.isPending}
          />}
        </Tabs.Content>

        <Tabs.Content value="html" className="min-h-0 flex-1 overflow-y-auto" key={searchParams.get('dir')}>
          <RepositoryDirectory key={JSON.stringify([repo.id, searchParams.get('dir')])} repo={repo}
            publicMode={publicMode} manageHolds={!publicMode && isAdmin && repo.type === 'hosted'} />
        </Tabs.Content>
        <RepositorySnippetsTab id={id} active={tab === 'snippets'} />

        {canViewSecurity && tab === 'security' && (
          <LazyRepositoryTab value="security" active load={loadSecurityTab}>
            {(SecurityTab) => (
              <Tabs.Content value="security" className="min-h-0 flex-1 overflow-y-auto data-[state=inactive]:hidden">
                <SecurityTab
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
          </LazyRepositoryTab>
        )}

        {isAdmin && (tab === 'retention' || visitedTabs.has('retention')) && (
          <LazyRepositoryTab value="retention" active={tab === 'retention'} load={loadRetentionTab}>
            {(RetentionTab) => <RetentionTab repo={repo} active={tab === 'retention'} />}
          </LazyRepositoryTab>
        )}
        {canRepoAdmin && (tab === 'settings' || visitedTabs.has('settings')) && (
          <LazyRepositoryTab value="settings" active={tab === 'settings'} load={loadSettingsTab}>
            {(SettingsTab) => (
              <SettingsTab
                repo={repo}
                active={tab === 'settings'}
                isAdmin={isAdmin}
                canManageRouting={canManageRouting}
                canManageSelectors={canManageSelectors}
              />
            )}
          </LazyRepositoryTab>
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
        open={pendingDeleteAsset?.repoId === id}
        onOpenChange={(open) => {
          if (!open) setPendingDeleteAsset(null);
        }}
        title={t('confirm.deleteAssetTitle')}
        description={t('confirm.deleteAssetDesc')}
        targetName={pendingDeleteAsset?.path}
        confirmLabel={t(deleteImpact.data?.recoveryDays ? 'recovery.move' : 'common.delete')}
        loading={deleteAssetMut.isPending}
        confirmDisabled={!deleteImpact.isSuccess || deleteAssetMut.isError}
        confirmCheckboxLabel={deleteImpact.data && (deleteImpact.data.held || deleteImpact.data.total > 0)
          ? t('impact.ack') : undefined}
        onConfirm={() => {
          if (pendingDeleteAsset?.repoId === id && deleteImpact.isSuccess && !deleteAssetMut.isError)
            deleteAssetMut.mutate({ target: pendingDeleteAsset, expectedSha256: deleteImpact.data.sha256, recoveryDays: deleteImpact.data.recoveryDays });
        }}
      >
        {deleteImpact.isPending && <p role="status">{t('common.loading')}</p>}
        {deleteImpact.isError && <ErrorState compact error={deleteImpact.error} onRetry={() => void deleteImpact.refetch()} />}
        {deleteImpact.data && <AssetDeleteSummary impact={deleteImpact.data} />}
        {deleteAssetMut.isError && <p className="text-xs text-[var(--status-warning-text)]">{t('impact.retry')}</p>}
      </ConfirmDialog>

    </div>
  );
}
