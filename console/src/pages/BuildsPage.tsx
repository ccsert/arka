import { useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowRight,
  ExternalLink,
  GitBranch,
  GitCommitHorizontal,
  Layers,
  Package,
  Rocket,
  Search,
  Tag,
  Trash2,
  X,
} from 'lucide-react';
import { deleteBuild, getBuild, listBuilds } from '../client/sdk.gen';
import { BuildPromoteModal, promotionChoices } from '../components/BuildPromoteModal';
import { AppTabsList, AppTabTrigger } from '../components/ui/AppTabs';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { PageHeader } from '../components/ui/PageHeader';
import { StatusBadge, type StatusTone } from '../components/ui/StatusBadge';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { formatBytes, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { isPlatformAdmin } from '../lib/m2Payloads';
import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { parsePropertyFilter } from '../lib/v11Payloads';

function statusTone(status: string): StatusTone {
  const s = status.toLowerCase();
  if (s === 'succeeded' || s === 'completed' || s === 'passed' || s === 'promoted') return 'success';
  if (s === 'failed' || s === 'blocked' || s === 'error') return 'danger';
  if (s === 'running' || s === 'pending' || s === 'planned') return 'info';
  return 'neutral';
}

export function BuildsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const { principal } = useAuth();
  const isAdmin = isPlatformAdmin(principal);

  const [nameFilter, setNameFilter] = useState('');
  const [propInput, setPropInput] = useState('');
  const [params, changeParams] = useSearchParams();
  const selectedId = params.get('buildId');
  function setSelectedId(id: string) {
    const next = new URLSearchParams(params);
    if (id) next.set('buildId', id);
    else next.delete('buildId');
    changeParams(next, { replace: true });
  }
  const [detailTab, setDetailTab] = useState('artifacts');
  const [promoting, setPromoting] = useState('');
  const [deleting, setDeleting] = useState('');
  const identity = [principal?.userId ?? principal?.username, principal?.role];

  const debouncedName = useDebouncedValue(nameFilter.trim(), 250);
  const parsedProp = parsePropertyFilter(propInput);
  const activePropFilter = parsedProp ? [`${parsedProp.key}=${parsedProp.value}`] : undefined;

  const reposQuery = useRepositoryDirectory();
  const repositories = reposQuery.data?.items ?? [];
  const statusLabel = (status: string): string => {
    switch (status.toLowerCase()) {
      case 'succeeded':
      case 'success':
        return t('builds.status.succeeded');
      case 'failed':
      case 'failure':
      case 'error':
        return t('builds.status.failed');
      case 'running':
      case 'in_progress':
        return t('builds.status.running');
      case 'pending':
      case 'queued':
        return t('builds.status.pending');
      case 'promoted':
        return t('builds.status.promoted');
      case 'canceled':
      case 'cancelled':
        return t('builds.status.canceled');
      default:
        return status;
    }
  };

  const repoById = useMemo(
    () => new Map(repositories.map((r) => [r.id, r])),
    [repositories],
  );

  const buildsQuery = useQuery({
    queryKey: ['builds', { name: debouncedName, property: activePropFilter }, ...identity],
    queryFn: async () =>
      unwrap(
        await listBuilds({
          query: {
            name: debouncedName || undefined,
            property: activePropFilter,
            limit: 100,
          },
        }),
      ),
  });

  const builds = buildsQuery.data?.items ?? [];
  const resolvedSelectedId = selectedId || builds[0]?.id || '';

  const detailQuery = useQuery({
    queryKey: ['builds', resolvedSelectedId, ...identity],
    enabled: Boolean(resolvedSelectedId),
    queryFn: async () =>
      unwrap(
        await getBuild({
          path: { id: resolvedSelectedId },
        }),
      ),
  });

  const deleteMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteBuild({ path: { id } })),
    onSuccess: () => {
      setDeleting('');
      setSelectedId('');
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['builds'] });
    },
    onError: (err) => {
      setDeleting('');
      toast.apiError(err);
    },
  });

  const detail = detailQuery.isSuccess ? detailQuery.data : null;
  const choices = useMemo(() => detail && reposQuery.isSuccess ? promotionChoices(detail, repositories) : [],
    [detail, repositories, reposQuery.isSuccess]);

  return (
    <div>
      <PageHeader title={t('builds.title')} subtitle={t('builds.subtitle')} />

      {/* Filter bar */}
      <div
        className="flex flex-wrap items-center gap-2.5 border-b px-6 py-3"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="w-full max-w-xs">
          <TextInput
            value={nameFilter}
            onChange={(value) => { setNameFilter(value); if (selectedId) setSelectedId(''); }}
            clearable
            placeholder={t('builds.filterName')}
            leftIcon={<Search className="h-3.5 w-3.5" />}
          />
        </div>
        <div className="w-full max-w-xs">
          <TextInput
            value={propInput}
            onChange={(value) => { setPropInput(value); if (selectedId) setSelectedId(''); }}
            clearable
            placeholder={t('builds.filterProperty')}
            leftIcon={<Tag className="h-3.5 w-3.5" />}
          />
        </div>
        {(nameFilter || propInput) && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setNameFilter('');
              setPropInput('');
            }}
          >
            <X className="h-3.5 w-3.5" />
            {t('common.clearFilters')}
          </Button>
        )}
      </div>

      {buildsQuery.isError ? (
        <ErrorState error={buildsQuery.error} onRetry={() => void buildsQuery.refetch()} />
      ) : (
        <div className="grid grid-cols-1 lg:grid-cols-12">
          {/* Left master list */}
          <div
            className="min-w-0 border-b max-lg:max-h-64 max-lg:overflow-y-auto lg:col-span-5 lg:border-b-0 lg:border-r"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            {buildsQuery.isLoading ? (
              <table className="w-full text-left text-[13px]">
                <tbody>
                  <TableSkeleton rows={5} columns={3} />
                </tbody>
              </table>
            ) : builds.length === 0 ? (
              <EmptyState
                icon={<Layers className="h-4 w-4" />}
                title={t('builds.empty')}
                description={t('builds.emptyHint')}
              />
            ) : (
              <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {builds.map((b) => {
                  const selected = b.id === resolvedSelectedId;
                  return (
                    <button
                      key={b.id}
                      type="button"
                      onClick={() => setSelectedId(b.id)}
                      className="flex w-full cursor-pointer flex-col gap-1.5 px-6 py-3 text-left transition-colors hover:bg-[var(--bg-hover)]"
                      style={{
                        backgroundColor: selected ? 'var(--bg-subtle)' : 'transparent',
                      }}
                    >
                      <div className="flex items-center justify-between gap-2">
                        <div className="flex min-w-0 items-center gap-2">
                          <span
                            className="truncate text-[13px] font-semibold"
                            style={{ color: selected ? 'var(--accent-text)' : 'var(--text-primary)' }}
                          >
                            {b.name}
                          </span>
                          <span
                            className="shrink-0 rounded border px-1.5 py-0.5 font-mono text-[11px]"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-surface)',
                              color: 'var(--text-secondary)',
                            }}
                          >
                            #{b.number}
                          </span>
                        </div>
                        <StatusBadge tone={statusTone(b.status)}>{statusLabel(b.status)}</StatusBadge>
                      </div>
                      <div
                        className="flex flex-wrap items-center gap-3 text-[11px]"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        <span className="inline-flex items-center gap-1 tabular-nums">
                          <Package className="h-3 w-3" />
                          {t('builds.artifactsCount', { count: b.artifactCount })}
                        </span>
                        {b.vcsBranch && (
                          <span className="inline-flex items-center gap-1 font-mono">
                            <GitBranch className="h-3 w-3" />
                            {b.vcsBranch}
                          </span>
                        )}
                        {b.vcsRevision && (
                          <span className="inline-flex items-center gap-1 font-mono">
                            <GitCommitHorizontal className="h-3 w-3" />
                            {b.vcsRevision.slice(0, 8)}
                          </span>
                        )}
                        <span className="ml-auto tabular-nums">{formatDate(b.createdAt)}</span>
                      </div>
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          {/* Right detail inspector */}
          <div className="lg:col-span-7">
            {!resolvedSelectedId ? (
              <div className="px-6 py-16 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('builds.selectHint')}
              </div>
            ) : detailQuery.isError ? (
              <ErrorState error={detailQuery.error} onRetry={() => void detailQuery.refetch()} />
            ) : detailQuery.isLoading || !detail ? (
              <div className="p-6 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('common.loading')}
              </div>
            ) : (
              <div>
                {/* Detail header */}
                <div
                  className="flex flex-wrap items-start justify-between gap-3 border-b px-6 py-4"
                  style={{ borderColor: 'var(--border-subtle)' }}
                >
                  <div className="space-y-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <h2 className="break-all text-base font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {detail.name}
                      </h2>
                      <span
                        className="rounded border px-1.5 py-0.5 font-mono text-xs"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-subtle)',
                          color: 'var(--text-secondary)',
                        }}
                      >
                        #{detail.number}
                      </span>
                      <StatusBadge tone={statusTone(detail.status)}>{statusLabel(detail.status)}</StatusBadge>
                    </div>
                    <div
                      className="flex flex-wrap items-center gap-3 text-xs"
                      style={{ color: 'var(--text-muted)' }}
                    >
                      {detail.vcsBranch && (
                        <span className="inline-flex items-center gap-1 font-mono">
                          <GitBranch className="h-3 w-3" />
                          {detail.vcsBranch}
                        </span>
                      )}
                      {detail.vcsRevision && (
                        <span className="inline-flex items-center gap-1 font-mono">
                          <GitCommitHorizontal className="h-3 w-3" />
                          {detail.vcsRevision}
                        </span>
                      )}
                      {detail.ciUrl && (
                        <a
                          href={detail.ciUrl}
                          target="_blank"
                          rel="noreferrer"
                          className="inline-flex items-center gap-1 hover:underline"
                          style={{ color: 'var(--accent-text)' }}
                        >
                          CI
                          <ExternalLink className="h-3 w-3" />
                        </a>
                      )}
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    {choices.length > 0 && (
                      <Button size="sm" variant="primary" onClick={() => setPromoting(detail.id)}>
                        <Rocket className="h-3.5 w-3.5" />
                        {t('builds.promoteBtn')}
                      </Button>
                    )}
                    {detail.canDelete && (
                      <Button size="sm" variant="secondary" onClick={() => setDeleting(detail.id)}>
                        <Trash2 className="h-3.5 w-3.5" />
                        {t('builds.deleteBtn')}
                      </Button>
                    )}
                  </div>
                </div>

                {/* Detail tabs */}
                <Tabs.Root value={detailTab} onValueChange={setDetailTab}>
                  <AppTabsList>
                    <AppTabTrigger value="artifacts">
                      {t('builds.tabArtifacts')} ({detail.artifacts?.length ?? 0})
                    </AppTabTrigger>
                    <AppTabTrigger value="dependencies">
                      {t('builds.tabDependencies')} ({detail.dependencies?.length ?? 0})
                    </AppTabTrigger>
                    <AppTabTrigger value="properties">
                      {t('builds.tabProperties')} ({detail.properties?.length ?? 0})
                    </AppTabTrigger>
                    <AppTabTrigger value="promotions">
                      {t('builds.tabPromotions')} ({detail.promotions?.length ?? 0})
                    </AppTabTrigger>
                  </AppTabsList>

                  <Tabs.Content value="artifacts">
                    {(detail.artifacts?.length ?? 0) === 0 ? (
                      <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                        {t('builds.noArtifacts')}
                      </div>
                    ) : (
                      <div className="overflow-x-auto">
                        <table className="w-full text-left text-[13px] max-sm:block">
                          <thead
                            className="max-sm:sr-only border-b text-[11px] font-medium uppercase tracking-wider"
                            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                          >
                            <tr>
                              <th className="px-6 py-2.5">{t('builds.colPath')}</th>
                              <th className="whitespace-nowrap px-4 py-2.5">{t('builds.colModule')}</th>
                              <th className="whitespace-nowrap px-4 py-2.5 text-right">{t('builds.colSize')}</th>
                              <th className="whitespace-nowrap px-6 py-2.5">SHA-256</th>
                            </tr>
                          </thead>
                          <tbody className="divide-y max-sm:block" style={{ borderColor: 'var(--border-subtle)' }}>
                            {(detail.artifacts ?? []).map((art, i) => {
                              const r = repoById.get(art.repositoryId);
                              return (
                                <tr key={`${art.repositoryId}-${art.path}-${i}`} className="lin-row max-sm:flex max-sm:flex-wrap max-sm:items-center max-sm:gap-x-3 max-sm:gap-y-1 max-sm:px-5 max-sm:py-3 max-sm:[&>td]:p-0">
                                  <td className="px-6 py-2.5 font-mono text-xs break-words max-sm:w-full max-sm:break-all">
                                    <Link
                                      to={`/repositories/${art.repositoryId}?path=${encodeURIComponent(art.path)}`}
                                      className="hover:underline"
                                      style={{ color: 'var(--accent-text)' }}
                                    >
                                      {r ? `${r.name}/` : ''}
                                      {art.path}
                                    </Link>
                                  </td>
                                  <td className="whitespace-nowrap px-4 py-2.5 font-mono text-xs max-sm:whitespace-normal max-sm:break-all" style={{ color: 'var(--text-secondary)' }}>
                                    {art.moduleName || '—'}
                                  </td>
                                  <td className="tabular-nums whitespace-nowrap px-4 py-2.5 text-right text-xs" style={{ color: 'var(--text-secondary)' }}>
                                    {formatBytes(art.sizeBytes)}
                                  </td>
                                  <td className="whitespace-nowrap px-6 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                    {art.sha256.slice(0, 16)}…
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </Tabs.Content>

                  <Tabs.Content value="dependencies">
                    {(detail.dependencies?.length ?? 0) === 0 ? (
                      <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                        {t('builds.noDependencies')}
                      </div>
                    ) : (
                      <div className="overflow-x-auto">
                        <table className="w-full text-left text-[13px] max-sm:block">
                          <thead
                            className="max-sm:sr-only border-b text-[11px] font-medium uppercase tracking-wider"
                            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
                          >
                            <tr>
                              <th className="px-6 py-2.5">{t('builds.colPath')}</th>
                              <th className="whitespace-nowrap px-4 py-2.5">{t('builds.colScope')}</th>
                              <th className="whitespace-nowrap px-4 py-2.5">{t('builds.colModule')}</th>
                              <th className="whitespace-nowrap px-6 py-2.5">SHA-256</th>
                            </tr>
                          </thead>
                          <tbody className="divide-y max-sm:block" style={{ borderColor: 'var(--border-subtle)' }}>
                            {(detail.dependencies ?? []).map((dep, i) => {
                              const r = dep.repositoryId ? repoById.get(dep.repositoryId) : undefined;
                              return (
                                <tr key={`${dep.path}-${i}`} className="lin-row max-sm:flex max-sm:flex-wrap max-sm:items-center max-sm:gap-x-3 max-sm:gap-y-1 max-sm:px-5 max-sm:py-3 max-sm:[&>td]:p-0">
                                  <td className="px-6 py-2.5 font-mono text-xs break-words max-sm:w-full max-sm:break-all" style={{ color: 'var(--text-primary)' }}>
                                    {r ? <Link className="text-[var(--accent-text)] hover:underline"
                                      to={'/repositories/' + r.id + '?view=tree&path=' + encodeURIComponent(dep.path)}>{r.name}/{dep.path}</Link> : dep.path}
                                    {!dep.repositoryId && (
                                      <span
                                        className="ml-2 rounded border px-1 py-0.5 text-[10px]"
                                        style={{
                                          borderColor: 'var(--border-subtle)',
                                          color: 'var(--text-muted)',
                                        }}
                                      >
                                        {t('builds.externalDep')}
                                      </span>
                                    )}
                                  </td>
                                  <td className="whitespace-nowrap px-4 py-2.5 font-mono text-xs max-sm:whitespace-normal max-sm:break-all" style={{ color: 'var(--text-secondary)' }}>
                                    {dep.scope || '—'}
                                  </td>
                                  <td className="whitespace-nowrap px-4 py-2.5 font-mono text-xs max-sm:whitespace-normal max-sm:break-all" style={{ color: 'var(--text-secondary)' }}>
                                    {dep.moduleName || '—'}
                                  </td>
                                  <td className="whitespace-nowrap px-6 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                    {dep.sha256 ? `${dep.sha256.slice(0, 16)}…` : '—'}
                                  </td>
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                    )}
                  </Tabs.Content>

                  <Tabs.Content value="properties" className="p-6">
                    {(detail.properties?.length ?? 0) === 0 ? (
                      <div className="py-6 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                        {t('builds.noProperties')}
                      </div>
                    ) : (
                      <div className="flex flex-wrap gap-2">
                        {(detail.properties ?? []).map((p) => (
                          <div
                            key={p.key}
                            className="inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-subtle)',
                            }}
                          >
                            <span className="font-mono font-medium" style={{ color: 'var(--accent-text)' }}>
                              {p.key}
                            </span>
                            <span style={{ color: 'var(--text-muted)' }}>=</span>
                            <span className="font-mono" style={{ color: 'var(--text-primary)' }}>
                              {p.value}
                            </span>
                          </div>
                        ))}
                      </div>
                    )}
                  </Tabs.Content>

                  <Tabs.Content value="promotions">
                    {(detail.promotions?.length ?? 0) === 0 ? (
                      <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                        {t('builds.noPromotions')}
                      </div>
                    ) : (
                      <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                        {(detail.promotions ?? []).map((promo) => {
                          const src = repoById.get(promo.sourceRepositoryId);
                          const dst = repoById.get(promo.targetRepositoryId);
                          return (
                            <div key={promo.id} className="space-y-1 px-6 py-3 text-xs">
                              <div className="flex flex-wrap items-center justify-between gap-2">
                                <div className="flex items-center gap-1.5 font-mono font-medium" style={{ color: 'var(--text-primary)' }}>
                                  <span>{src?.name ?? promo.sourceRepositoryId}</span>
                                  <ArrowRight className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                                  <span>{dst?.name ?? promo.targetRepositoryId}</span>
                                </div>
                                <StatusBadge tone={statusTone(promo.status)}>{statusLabel(promo.status)}</StatusBadge>
                              </div>
                              <div className="flex flex-wrap items-center gap-3 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                <span className="font-mono">
                                  {t('builds.promoteStatPromoted', { count: promo.promotedCount })} ·{' '}
                                  {t('builds.promoteStatSkipped', { count: promo.skippedCount })}
                                </span>
                                {promo.comment && <span>{promo.comment}</span>}
                                <span className="ml-auto tabular-nums">{formatDate(promo.createdAt)}</span>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </Tabs.Content>
                </Tabs.Root>

                {promoting === detail.id && choices.length > 0 && (
                  <BuildPromoteModal
                    key={detail.id}
                    open
                    onOpenChange={(open) => { if (!open) setPromoting(''); }}
                    build={detail}
                    choices={choices}
                    isAdmin={isAdmin}
                    onPromoted={() => setDetailTab('promotions')}
                  />
                )}

                {detail.canDelete && deleting === detail.id && (
                  <ConfirmDialog
                    open
                    onOpenChange={(open) => { if (!open) setDeleting(''); }}
                    title={t('builds.deleteConfirmTitle')}
                    description={t('builds.deleteConfirmDesc')}
                    targetName={`${detail.name} #${detail.number}`}
                    confirmLabel={t('common.delete')}
                    loading={deleteMut.isPending}
                    onConfirm={() => deleteMut.mutate(detail.id)}
                  />
                )}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
