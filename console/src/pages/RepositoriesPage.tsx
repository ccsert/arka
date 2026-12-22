import { useEffect, useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { hashKey, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Check,
  Minus,
  Database,
  Globe,
  Plus,
  Search,
  Settings,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import {
  createRepository,
  deleteRepository,
  listFormats,
  listRepositories,
  listStoragePools,
  updateRepository,
} from '../client/sdk.gen';
import type { Repository } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { RepositoryClientEndpoint } from '../components/RepositoryClientEndpoint';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { GroupMemberOrderEditor } from '../components/ui/GroupMemberOrderEditor';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { NumberInput } from '../components/ui/NumberInput';
import { PageHeader } from '../components/ui/PageHeader';
import { SegmentedControl } from '../components/ui/SegmentedControl';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge } from '../components/ui/StatusBadge';
import { AppSwitch } from '../components/ui/Switch';
import { ListSkeleton, TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { WritePolicyBadge, WritePolicySelector } from '../components/ui/WritePolicyBadge';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { buildCreateRepositoryWritePolicy, type WritePolicy } from '../lib/m1Payloads';
import { hasRepoAction, isPlatformAdmin } from '../lib/m2Payloads';
import {
  APT_REFRESH_MAX_SECONDS,
  APT_REFRESH_PRESETS,
  APT_VALIDITY_MAX_SECONDS,
  buildAptFormatConfig,
  buildRpmFormatConfig,
  computeAptAutoValiditySeconds,
  RPM_REPODATA_DEPTH_MAX,
  RPM_REPODATA_DEPTH_MIN,
  validateAptFormatConfig,
  validateRpmFormatConfig,
} from '../lib/m4Payloads';

const MIB = 1024 * 1024;
const PAGE_SIZE = 50;
const DIRECTORY_QUERY_MAX_LENGTH = 256;

type SortField = 'name' | 'assets' | 'size' | 'quota';
type SortDir = 'asc' | 'desc';

export function RepositoriesPage() {
  const { t } = useI18n();
  const { principal, loading, hasToken } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();

  const isAdmin = isPlatformAdmin(principal);

  const formatFilter = searchParams.get('format') || '__all__';
  const [typeFilter, setTypeFilter] = useState<'all' | 'hosted' | 'proxy' | 'group'>('all');
  const [accessFilter, setAccessFilter] = useState<'all' | 'public' | 'private'>('all');
  const [search, setSearch] = useState('');
  const query = useDebouncedValue(search.trim(), 250);
  const [sortField, setSortField] = useState<SortField>('name');
  const [sortDir, setSortDir] = useState<SortDir>('asc');
  const [dialogOpen, setDialogOpen] = useState(() => isAdmin && searchParams.get('create') === '1');
  const [pendingDelete, setPendingDelete] = useState<{ id: string; name: string } | null>(null);

  useEffect(() => {
    if (searchParams.get('create') === '1') {
      if (isAdmin) setDialogOpen(true);
      const next = new URLSearchParams(searchParams);
      next.delete('create');
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, isAdmin]);

  const handleFormatChange = (val: string) => {
    const next = new URLSearchParams(searchParams);
    if (val === '__all__') {
      next.delete('format');
    } else {
      next.set('format', val);
    }
    setSearchParams(next, { replace: true });
  };

  const toggleSort = (field: SortField) => {
    if (sortField === field) {
      setSortDir((d) => (d === 'asc' ? 'desc' : 'asc'));
    } else {
      setSortField(field);
      setSortDir(field === 'name' ? 'asc' : 'desc');
    }
  };

  const formats = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const poolsQuery = useQuery({
    queryKey: ['storage-pools'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await listStoragePools()),
  });

  const directoryFilters = {
    q: query || undefined,
    format: formatFilter === '__all__' ? undefined : formatFilter,
    type: typeFilter === 'all' ? undefined : typeFilter,
    access: accessFilter === 'all' ? undefined : accessFilter,
    sort: sortField,
    direction: sortDir,
  };
  const directoryKey = ['repositories', principal?.userId ?? principal?.username ?? null, principal?.role ?? null, directoryFilters] as const;
  const paginationKey = hashKey(directoryKey);
  const [pagination, setPagination] = useState({ key: paginationKey, page: 0 });
  const page = pagination.key === paginationKey ? pagination.page : 0;
  if (pagination.key !== paginationKey) {
    // Reset before the query sees the new filters, including URL navigation.
    setPagination({ key: paginationKey, page: 0 });
  }
  const setPage = (next: number) => setPagination({ key: paginationKey, page: next });
  const repos = useQuery({
    queryKey: [...directoryKey, page],
    placeholderData: (previous, query) =>
      query && hashKey(query.queryKey.slice(0, -1)) === paginationKey ? previous : undefined,
    enabled: !loading && (!hasToken || Boolean(principal)),
    staleTime: 15_000,
    queryFn: async () => unwrap(await listRepositories({
      query: { ...directoryFilters, limit: PAGE_SIZE, offset: page * PAGE_SIZE },
    })),
  });
  const repoList = repos.isPlaceholderData ? [] : repos.data?.items ?? [];
  const total = repos.data?.total ?? 0;
  const lastPage = Math.max(0, Math.ceil(total / PAGE_SIZE) - 1);
  useEffect(() => {
    if (repos.data && !repos.isPlaceholderData && page > lastPage) {
      setPagination({ key: paginationKey, page: lastPage });
    }
  }, [repos.data, repos.isPlaceholderData, page, lastPage, paginationKey]);

  const selectionKey = JSON.stringify([paginationKey, page]);
  const [selection, setSelection] = useState<{ key: string; ids: Set<string> }>({ key: '', ids: new Set() });
  const selectedIds = selection.key === selectionKey ? selection.ids : new Set<string>();
  if (selection.key !== selectionKey) setSelection({ key: selectionKey, ids: new Set() });
  const selected = repoList.filter((repo) => selectedIds.has(repo.id));
  const [accessChange, setAccessChange] = useState<{ anonymousRead: boolean; targets: Repository[] } | null>(null);
  const [failedAccess, setFailedAccess] = useState<{ repo: Repository; message: string }[]>([]);
  const [appliedAccess, setAppliedAccess] = useState(0);

  const bulkAccess = useMutation({
    mutationFn: async ({ anonymousRead, targets }: NonNullable<typeof accessChange>) => {
      const failed: typeof failedAccess = [];
      for (const repo of targets) {
        try {
          const result = unwrap(await updateRepository({ path: { id: repo.id }, body: { anonymousRead } }));
          if (result.anonymousRead !== anonymousRead) throw new Error(t('repos.bulkUnconfirmed'));
          void qc.invalidateQueries({ queryKey: ['repository', repo.id] });
        } catch (error) {
          failed.push({ repo, message: error instanceof Error ? error.message : t('repos.bulkUnconfirmed') });
        }
      }
      return { failed, changed: targets.length - failed.length };
    },
    onSuccess: async ({ failed, changed }) => {
      await qc.invalidateQueries({ queryKey: ['repositories'] });
      setAppliedAccess((count) => count + changed);
      setFailedAccess(failed);
      if (failed.length === 0) {
        toast.success(t('repos.bulkDone', { count: appliedAccess + changed }));
        setAccessChange(null);
        setSelection({ key: selectionKey, ids: new Set() });
      }
    },
  });

  const toggleSelection = (id: string) => {
    const ids = new Set(selectedIds);
    if (ids.has(id)) ids.delete(id); else ids.add(id);
    setSelection({ key: selectionKey, ids });
  };

  const openAccessChange = (anonymousRead: boolean) => {
    const targets = selected.filter((repo) => repo.anonymousRead !== anonymousRead);
    if (!isAdmin || !targets.length) return;
    setAppliedAccess(0);
    setFailedAccess([]);
    setAccessChange({ anonymousRead, targets });
  };

  const deleteMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteRepository({ path: { id } })),
    onSuccess: () => {
      setPendingDelete(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const formatList = formats.data?.items ?? [];

  const hasActiveFilters =
    formatFilter !== '__all__' || typeFilter !== 'all' || accessFilter !== 'all' || search.trim() !== '';

  const clearFilters = () => {
    handleFormatChange('__all__');
    setTypeFilter('all');
    setAccessFilter('all');
    setSearch('');
  };

  return (
    <div>
      <PageHeader
        title={t('repos.title')}
        subtitle={t('repos.subtitle')}
        actions={
          isAdmin ? (
            <Button variant="primary" size="sm" onClick={() => setDialogOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('repos.new')}
            </Button>
          ) : undefined
        }
      />

      {/* Filter Bar */}
      <div
        className="flex flex-wrap items-center justify-between gap-2.5 border-b px-6 py-2.5"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="flex flex-wrap items-center gap-2">
          <TextInput
            value={search}
            onChange={setSearch}
            maxLength={DIRECTORY_QUERY_MAX_LENGTH}
            clearable
            placeholder={t('common.search')}
            leftIcon={<Search className="h-3.5 w-3.5" />}
            className="w-52 sm:w-60"
          />

          <AppSelect
            searchable
            value={formatFilter}
            onValueChange={handleFormatChange}
            className="w-48"
            options={[
              { value: '__all__', label: t('common.allFormats') },
              ...formatList.map((f) => ({
                value: f.name,
                label: f.displayName,
                icon: <FormatIcon format={f.name} size="sm" />,
              })),
            ]}
          />

          <SegmentedControl
            value={typeFilter}
            onChange={setTypeFilter}
            options={[
              { value: 'all', label: t('common.allTypes') },
              { value: 'hosted', label: t('common.hosted') },
              { value: 'proxy', label: t('common.proxy') },
              { value: 'group', label: t('common.group') },
            ]}
          />

          <SegmentedControl
            value={accessFilter}
            onChange={setAccessFilter}
            options={[
              { value: 'all', label: t('common.allAccess') },
              { value: 'public', label: t('common.public') },
              { value: 'private', label: t('common.private') },
            ]}
          />
        </div>

        <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
          <span className="tabular-nums whitespace-nowrap">
            {t('repos.showingCount', { shown: repoList.length, total })}
          </span>
          {hasActiveFilters && (
            <Button size="sm" variant="ghost" onClick={clearFilters}>
              <X className="h-3 w-3" />
              {t('common.clearFilters')}
            </Button>
          )}
        </div>
      </div>

      {isAdmin && selected.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-6 py-2 text-xs">
          <span className="mr-1 font-medium tabular-nums" role="status">{t('repos.bulkSelected', { count: selected.length })}</span>
          <Button size="sm" variant="secondary" disabled={selected.every((repo) => repo.anonymousRead)}
            onClick={() => openAccessChange(true)}>{t('repos.bulkEnable')}</Button>
          <Button size="sm" variant="secondary" disabled={selected.every((repo) => !repo.anonymousRead)}
            onClick={() => openAccessChange(false)}>{t('repos.bulkDisable')}</Button>
          <Button size="sm" variant="ghost" onClick={() => setSelection({ key: selectionKey, ids: new Set() })}>{t('repos.bulkClear')}</Button>
        </div>
      )}

      {/* Full-bleed Linear Table */}
      {repos.isError ? (
        <ErrorState error={repos.error} onRetry={() => void repos.refetch()} />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-[13px]">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-muted)',
              }}
            >
              <tr>
                {isAdmin && <th className="w-10 pl-5">
                  <RepositorySelection checked={repoList.length > 0 && selected.length === repoList.length}
                    mixed={selected.length > 0 && selected.length < repoList.length}
                    disabled={repoList.length === 0}
                    label={t('repos.bulkSelectPage')}
                    onChange={() => setSelection({ key: selectionKey, ids: new Set(
                      selected.length === repoList.length ? [] : repoList.map((repo) => repo.id),
                    ) })} />
                </th>}
                <th className={isAdmin ? 'whitespace-nowrap px-2 py-2.5' : 'whitespace-nowrap px-6 py-2.5'}>
                  <SortHeader
                    label={t('repos.colName')}
                    active={sortField === 'name'}
                    dir={sortDir}
                    onClick={() => toggleSort('name')}
                  />
                </th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('repos.colType')}</th>
                <th className="hidden whitespace-nowrap px-4 py-2.5 sm:table-cell">{t('repos.colAccess')}</th>
                <th className="whitespace-nowrap px-4 py-2.5 text-right">
                  <SortHeader
                    label={t('repos.colAssets')}
                    active={sortField === 'assets'}
                    dir={sortDir}
                    align="right"
                    onClick={() => toggleSort('assets')}
                  />
                </th>
                <th className="whitespace-nowrap px-4 py-2.5">
                  <div className="inline-flex items-center gap-2">
                    <SortHeader
                      label={t('repos.colSize')}
                      active={sortField === 'size'}
                      dir={sortDir}
                      onClick={() => toggleSort('size')}
                    />
                    <span style={{ color: 'var(--border-strong)' }}>/</span>
                    <SortHeader
                      label={t('repos.colQuota')}
                      active={sortField === 'quota'}
                      dir={sortDir}
                      onClick={() => toggleSort('quota')}
                    />
                  </div>
                </th>
                <th className="hidden whitespace-nowrap px-4 py-2.5 xl:table-cell">{t('repos.colEndpoint')}</th>
                <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {(repos.isPending || repos.isPlaceholderData) ? (
                <TableSkeleton rows={6} columns={isAdmin ? 8 : 7} />
              ) : repoList.length === 0 ? (
                <tr>
                  <td colSpan={isAdmin ? 8 : 7}>
                    <EmptyState
                      icon={<Database className="h-4 w-4" />}
                      title={t('repos.empty')}
                      action={
                        hasActiveFilters ? (
                          <Button size="sm" variant="secondary" onClick={clearFilters}>
                            {t('common.clearFilters')}
                          </Button>
                        ) : isAdmin ? (
                          <Button size="sm" variant="primary" onClick={() => setDialogOpen(true)}>
                            <Plus className="h-3.5 w-3.5" />
                            {t('repos.new')}
                          </Button>
                        ) : undefined
                      }
                    />
                  </td>
                </tr>
              ) : (
                repoList.map((repo) => {
                  return (
                    <tr key={repo.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                      {isAdmin && <td className="w-10 pl-5">
                        <RepositorySelection checked={selectedIds.has(repo.id)} label={t('repos.bulkSelectRepo', { name: repo.name })}
                          onChange={() => toggleSelection(repo.id)} />
                      </td>}
                      <td className={isAdmin ? 'px-2 py-2.5' : 'px-6 py-2.5'}>
                        <div className="flex min-w-0 items-center gap-2.5">
                          <FormatIcon format={repo.format} size="sm" framed />
                          <Link
                            to={`/repositories/${repo.id}`}
                            className="truncate font-medium hover:underline"
                            style={{ color: 'var(--text-primary)' }}
                            title={repo.name}
                          >
                            {repo.name}
                          </Link>
                          <span
                            className="shrink-0 rounded border px-1.5 py-0.25 font-mono text-[10px]"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-subtle)',
                              color: 'var(--text-muted)',
                            }}
                          >
                            {repo.format}
                          </span>
                        </div>
                      </td>
                      <td className="whitespace-nowrap px-4 py-2.5">
                        <div className="inline-flex items-center gap-1.5">
                          <RepoTypeBadge type={repo.type} />
                          {repo.type === 'hosted' && <WritePolicyBadge policy={repo.writePolicy} />}
                          {repo.type === 'proxy' && repo.proxyPolicy?.outboundBlocked && (
                            <StatusBadge tone="warning" dot={false}>
                              {t('proxyPolicy.outboundBlockedShort')}
                            </StatusBadge>
                          )}
                        </div>
                      </td>
                      <td className="hidden whitespace-nowrap px-4 py-2.5 sm:table-cell">
                        <AccessBadge anonymousRead={repo.anonymousRead} />
                      </td>
                      <td className="tabular-nums whitespace-nowrap px-4 py-2.5 text-right text-xs" style={{ color: 'var(--text-secondary)' }}>
                        {repo.assetCount}
                      </td>
                      <td className="tabular-nums whitespace-nowrap px-4 py-2.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                        <div>{formatBytes(repo.totalBytes)}</div>
                        {repo.quotaBytes > 0 && (
                          <div className="mt-1 space-y-0.5">
                            <div
                              className="h-1 w-24 overflow-hidden rounded-full"
                              style={{ backgroundColor: 'var(--bg-active)' }}
                            >
                              <div
                                className="h-full rounded-full"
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
                            </div>
                            <div className="flex items-center gap-1.5 text-[10px]">
                              <span>/ {formatBytes(repo.quotaBytes)}</span>
                              {repo.quotaStatus === 'warning' && (
                                <span className="font-medium" style={{ color: 'var(--status-warning-text)' }}>
                                  {t('repos.quotaWarn')}
                                </span>
                              )}
                              {repo.quotaStatus === 'exceeded' && (
                                <span className="font-medium" style={{ color: 'var(--status-danger-text)' }}>
                                  {t('repos.quotaExceeded')}
                                </span>
                              )}
                            </div>
                          </div>
                        )}
                      </td>
                      <td className="hidden whitespace-nowrap px-4 py-2.5 font-mono text-xs xl:table-cell" style={{ color: 'var(--text-muted)' }}>
                        <RepositoryClientEndpoint repo={repo} />
                      </td>
                      <td className="whitespace-nowrap px-6 py-2.5 text-right">
                        <div className="inline-flex items-center gap-1">
                          <span className="xl:hidden">
                            <RepositoryClientEndpoint repo={repo} compact />
                          </span>
                          {repo.type === 'hosted' &&
                            hasRepoAction(repo, 'write') &&
                            repo.writePolicy !== 'deny' && (
                              <Link
                                to={`/repositories/${repo.id}?action=upload`}
                                className="rounded p-1 transition-colors hover:bg-[var(--bg-hover)]"
                                style={{ color: 'var(--text-muted)' }}
                                title={t('repos.actionUpload')}
                                aria-label={t('repos.actionUpload')}
                              >
                                <Upload className="h-3.5 w-3.5" />
                              </Link>
                            )}
                          {hasRepoAction(repo, 'admin') && (
                            <Link
                              to={`/repositories/${repo.id}?tab=settings`}
                              className="rounded p-1 transition-colors hover:bg-[var(--bg-hover)]"
                              style={{ color: 'var(--text-muted)' }}
                              title={t('repos.actionSettings')}
                              aria-label={t('repos.actionSettings')}
                            >
                              <Settings className="h-3.5 w-3.5" />
                            </Link>
                          )}
                          {isAdmin && (
                            <button
                              type="button"
                              onClick={() => setPendingDelete({ id: repo.id, name: repo.name })}
                              className="cursor-pointer rounded p-1 transition-colors hover:bg-[var(--status-danger-bg)]"
                              style={{ color: 'var(--text-muted)' }}
                              title={t('common.delete')}
                              aria-label={t('common.delete')}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
          {lastPage > 0 && (
            <div className="flex items-center justify-end gap-3 px-4 py-2 text-xs">
              <Button size="sm" variant="secondary" disabled={repos.isPlaceholderData || page === 0} onClick={() => setPage(page - 1)}>{t('search.prev')}</Button>
              <span aria-live="polite">{page + 1} / {lastPage + 1}</span>
              <Button size="sm" variant="secondary" disabled={repos.isPlaceholderData || page >= lastPage} onClick={() => setPage(page + 1)}>{t('search.next')}</Button>
            </div>
          )}
        </div>
      )}

      {isAdmin && (
        <CreateRepositoryModal
          open={dialogOpen}
          onOpenChange={setDialogOpen}
          formats={formatList.map((f) => ({ name: f.name, displayName: f.displayName }))}
          pools={(poolsQuery.data?.items ?? []).map((p) => ({
            id: p.id,
            name: p.name,
            driver: p.driver,
            isDefault: p.isDefault,
          }))}
          initialFormat={formatFilter !== '__all__' ? formatFilter : undefined}
          onCreated={() => {
            setDialogOpen(false);
            toast.success(t('toast.created'));
            void qc.invalidateQueries({ queryKey: ['repositories'] });
          }}
        />
      )}

      {isAdmin && accessChange && <Modal open onOpenChange={(open) => {
        if (!open && !bulkAccess.isPending) setAccessChange(null);
      }} title={t(accessChange.anonymousRead ? 'repos.bulkEnable' : 'repos.bulkDisable')}
        description={t(accessChange.anonymousRead ? 'repos.bulkEnableImpact' : 'repos.bulkDisableImpact')}>
        {failedAccess.length ? (
          <div role="alert" className="text-xs">
            <p className="mb-2 font-medium">{t('repos.bulkPartial', { changed: appliedAccess, failed: failedAccess.length })}</p>
            <ul className="max-h-52 divide-y divide-[var(--border-subtle)] overflow-auto">
              {failedAccess.map(({ repo, message }) => <li key={repo.id} className="break-words py-1.5">
                <span className="font-mono font-medium">{repo.name}</span>: {message}
              </li>)}
            </ul>
          </div>
        ) : (
          <ul className="max-h-52 divide-y divide-[var(--border-subtle)] overflow-auto text-xs">
            {accessChange.targets.map((repo) => <li key={repo.id} className="flex items-center justify-between gap-2 py-1.5">
              <span className="truncate font-mono" title={repo.name}>{repo.name}</span>
              <RepoTypeBadge type={repo.type} />
            </li>)}
          </ul>
        )}
        <footer className="mt-4 flex justify-end gap-2">
          <Button size="sm" variant="secondary" disabled={bulkAccess.isPending} onClick={() => setAccessChange(null)}>
            {t(failedAccess.length ? 'common.close' : 'common.cancel')}
          </Button>
          <Button size="sm" variant="primary" disabled={bulkAccess.isPending} onClick={() => bulkAccess.mutate({
            anonymousRead: accessChange.anonymousRead,
            targets: failedAccess.length ? failedAccess.map(({ repo }) => repo) : accessChange.targets,
          })}>
            {bulkAccess.isPending ? t('common.loading') : failedAccess.length ? t('repos.bulkRetry') : t('repos.bulkApply', { count: accessChange.targets.length })}
          </Button>
        </footer>
      </Modal>}

      <ConfirmDialog
        open={Boolean(pendingDelete)}
        onOpenChange={(open) => {
          if (!open) setPendingDelete(null);
        }}
        title={t('confirm.deleteRepoTitle')}
        description={t('confirm.deleteRepoDesc')}
        impact={t('confirm.deleteRepoImpact')}
        targetName={pendingDelete?.name}
        confirmText={pendingDelete?.name}
        confirmLabel={t('common.delete')}
        loading={deleteMut.isPending}
        onConfirm={() => {
          if (pendingDelete) deleteMut.mutate(pendingDelete.id);
        }}
      />
    </div>
  );
}

function RepositorySelection({ checked, mixed = false, disabled = false, label, onChange }: {
  checked: boolean; mixed?: boolean; disabled?: boolean; label: string; onChange: () => void;
}) {
  return <button type="button" role="checkbox" aria-checked={mixed ? 'mixed' : checked} aria-label={label}
    title={label} disabled={disabled} onClick={onChange}
    className="grid size-4 place-items-center rounded border border-[var(--border-strong)] focus-visible:outline-2 focus-visible:outline-[var(--accent)] disabled:opacity-40"
    style={{ backgroundColor: checked || mixed ? 'var(--accent)' : undefined, color: checked || mixed ? 'white' : undefined }}>
    {checked ? <Check size={12} /> : mixed ? <Minus size={12} /> : null}
  </button>;
}

function SortHeader({
  label,
  active,
  dir,
  align = 'left',
  onClick,
}: {
  label: string;
  active: boolean;
  dir: SortDir;
  align?: 'left' | 'right';
  onClick: () => void;
}) {
  const Icon = !active ? ArrowUpDown : dir === 'asc' ? ArrowUp : ArrowDown;
  return (
    <button
      type="button"
      onClick={onClick}
      className={`inline-flex cursor-pointer items-center gap-1 whitespace-nowrap uppercase tracking-wider transition-colors hover:text-[var(--text-primary)] ${
        align === 'right' ? 'flex-row-reverse' : ''
      }`}
      style={{ color: active ? 'var(--text-primary)' : 'var(--text-muted)' }}
    >
      <span>{label}</span>
      <Icon className="h-3 w-3 shrink-0 opacity-75" />
    </button>
  );
}

function CreateRepositoryModal({
  open,
  onOpenChange,
  formats,
  pools,
  initialFormat,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  formats: { name: string; displayName: string }[];
  pools: { id: string; name: string; driver: string; isDefault: boolean }[];
  initialFormat?: string;
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState('');
  const [format, setFormat] = useState(initialFormat ?? formats[0]?.name ?? 'maven');
  const [type, setType] = useState<'hosted' | 'proxy' | 'group'>('hosted');
  const [writePolicy, setWritePolicy] = useState<WritePolicy>('allow');
  const [poolId, setPoolId] = useState('__default__');
  const [quotaMiB, setQuotaMiB] = useState(0);
  const [quotaWarnPercent, setQuotaWarnPercent] = useState(80);
  const [description, setDescription] = useState('');
  const [anonymousRead, setAnonymousRead] = useState(true);
  const [upstreamUrl, setUpstreamUrl] = useState('');
  const [proxyUrl, setProxyUrl] = useState('');
  const [proxyUsername, setProxyUsername] = useState('');
  const [proxyPassword, setProxyPassword] = useState('');
  const [cacheTtlSeconds, setCacheTtlSeconds] = useState(3600);
  const [metadataCacheTtlSeconds, setMetadataCacheTtlSeconds] = useState(300);
  const [negativeCacheTtlSeconds, setNegativeCacheTtlSeconds] = useState(60);
  const [streamingDownloadEnabled, setStreamingDownloadEnabled] = useState(false);
  const [repodataDepth, setRepodataDepth] = useState(0);
  const [aptRefreshSeconds, setAptRefreshSeconds] = useState(0);
  const [aptValiditySeconds, setAptValiditySeconds] = useState(0);
  const [formatConfigError, setFormatConfigError] = useState('');
  const [memberIds, setMemberIds] = useState<string[]>([]);
  const { principal } = useAuth();
  const members = useQuery({
    queryKey: ['repositories', principal?.userId ?? principal?.username ?? null, principal?.role ?? null, 'group-members', format],
    enabled: open && type === 'group',
    queryFn: async () => unwrap(await listRepositories({ query: { format, skipStats: true } })),
  });

  useEffect(() => {
    if (initialFormat) setFormat(initialFormat);
  }, [initialFormat]);

  const buildCreateFormatConfig = () => {
    if (format === 'rpm') return buildRpmFormatConfig(repodataDepth);
    if (format === 'apt') {
      return buildAptFormatConfig({
        aptSignatureRefreshSeconds: aptRefreshSeconds,
        aptSignatureValiditySeconds: aptValiditySeconds,
      });
    }
    return undefined;
  };

  const createMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createRepository({
          body: {
            name,
            format,
            type,
            writePolicy: buildCreateRepositoryWritePolicy(type, writePolicy),
            formatConfig: buildCreateFormatConfig(),
            poolId: poolId === '__default__' ? undefined : poolId,
            quotaBytes: quotaMiB > 0 ? quotaMiB * MIB : 0,
            quotaWarnPercent,
            description,
            anonymousRead,
            upstream:
              type === 'proxy'
                ? {
                    url: upstreamUrl,
                    proxyUrl: proxyUrl.trim() || undefined,
                    proxyUsername: proxyUsername.trim() || undefined,
                    proxyPassword: proxyPassword || undefined,
                    cacheTtlSeconds,
                    metadataCacheTtlSeconds,
                    negativeCacheTtlSeconds,
                    pullThroughPersist: true,
                    streamingDownloadEnabled,
                  }
                : undefined,
            memberIds: type === 'group' ? memberIds : undefined,
          },
        }),
      ),
    onSuccess: () => {
      setName('');
      setDescription('');
      setWritePolicy('allow');
      setPoolId('__default__');
      setQuotaMiB(0);
      setQuotaWarnPercent(80);
      setUpstreamUrl('');
      setProxyUrl('');
      setProxyUsername('');
      setProxyPassword('');
      setCacheTtlSeconds(3600);
      setMetadataCacheTtlSeconds(300);
      setNegativeCacheTtlSeconds(60);
      setStreamingDownloadEnabled(false);
      setRepodataDepth(0);
      setAptRefreshSeconds(0);
      setAptValiditySeconds(0);
      setFormatConfigError('');
      setMemberIds([]);
      onCreated();
    },
  });

  const eligibleMembers = members.data?.items ?? [];

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    setFormatConfigError('');
    if (format === 'rpm' && validateRpmFormatConfig(repodataDepth)) {
      setFormatConfigError(t('formatCfg.rpmDepthInvalid'));
      return;
    }
    if (format === 'apt') {
      const aptErr = validateAptFormatConfig({
        aptSignatureRefreshSeconds: aptRefreshSeconds,
        aptSignatureValiditySeconds: aptValiditySeconds,
      });
      if (aptErr === 'refresh_out_of_range') {
        setFormatConfigError(t('formatCfg.aptErrRefreshRange'));
        return;
      }
      if (aptErr === 'validity_requires_refresh') {
        setFormatConfigError(t('formatCfg.aptErrValidityNeedsRefresh'));
        return;
      }
      if (aptErr === 'validity_must_exceed_refresh') {
        setFormatConfigError(t('formatCfg.aptErrValidityMustExceed'));
        return;
      }
      if (aptErr === 'validity_out_of_range') {
        setFormatConfigError(t('formatCfg.aptErrValidityRange'));
        return;
      }
    }
    createMut.mutate();
  };

  return (
    <Modal open={open} onOpenChange={onOpenChange} title={t('repos.dialogTitle')} size="lg">
      <form onSubmit={handleSubmit} className="space-y-3.5">
        <div className="grid grid-cols-2 gap-3">
          <AppSelect
            searchable
            label={t('repos.fieldFormat')}
            value={format}
            onValueChange={(v) => {
              setFormat(v);
              setMemberIds([]);
            }}
            options={formats.map((f) => ({
              value: f.name,
              label: f.displayName,
              icon: <FormatIcon format={f.name} size="sm" />,
            }))}
          />
          <AppSelect
            label={t('repos.fieldType')}
            value={type}
            onValueChange={(v) => {
              if (v === 'hosted' || v === 'proxy' || v === 'group') setType(v);
            }}
            options={[
              { value: 'hosted', label: t('common.hosted') },
              { value: 'proxy', label: t('common.proxy') },
              { value: 'group', label: t('common.group') },
            ]}
          />
        </div>

        <TextInput
          label={t('repos.fieldName')}
          value={name}
          onChange={setName}
          required
          placeholder="maven-releases"
        />

        <TextInput
          label={t('repos.fieldDesc')}
          value={description}
          onChange={setDescription}
          placeholder="..."
        />

        {type === 'hosted' && (
          <WritePolicySelector value={writePolicy} onChange={setWritePolicy} />
        )}

        {pools.length > 0 && type !== 'group' && (
          <AppSelect
            label={t('repos.fieldPool')}
            value={poolId}
            onValueChange={setPoolId}
            options={[
              { value: '__default__', label: t('repos.fieldPoolDefault') },
              ...pools.map((p) => ({
                value: p.id,
                label: p.isDefault ? `${p.name} (${t('pools.defaultBadge')})` : p.name,
                description: p.driver.toUpperCase(),
              })),
            ]}
          />
        )}

        {type !== 'group' && (
          <div className="grid grid-cols-2 gap-3">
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
        )}

        {type === 'proxy' && (
          <div className="space-y-3">
            <TextInput
              label={t('repos.fieldUpstream')}
              type="url"
              value={upstreamUrl}
              onChange={setUpstreamUrl}
              required
              placeholder="https://repo1.maven.org/maven2"
              leftIcon={<Globe className="h-3.5 w-3.5" />}
            />
            <TextInput
              label={t('repos.fieldOutboundProxy')}
              value={proxyUrl}
              onChange={setProxyUrl}
              placeholder="http://proxy.corp:8080 or socks5h://127.0.0.1:1080"
            />
            {proxyUrl.trim() !== '' && (
              <div className="grid grid-cols-2 gap-2">
                <TextInput
                  label={t('repos.fieldProxyUser')}
                  value={proxyUsername}
                  onChange={setProxyUsername}
                  placeholder="proxy-user"
                />
                <TextInput
                  label={t('repos.fieldProxyPass')}
                  type="password"
                  value={proxyPassword}
                  onChange={setProxyPassword}
                  placeholder="••••••••"
                />
              </div>
            )}
            <div className="grid grid-cols-3 gap-2">
              <NumberInput
                label={t('repos.fieldCacheTtl')}
                value={cacheTtlSeconds}
                onChange={setCacheTtlSeconds}
                min={0}
                max={2592000}
                step={300}
                unit="s"
              />
              <NumberInput
                label={t('repos.fieldMetaTtl')}
                value={metadataCacheTtlSeconds}
                onChange={setMetadataCacheTtlSeconds}
                min={0}
                max={86400}
                step={60}
                unit="s"
              />
              <NumberInput
                label={t('repos.fieldNegTtl')}
                value={negativeCacheTtlSeconds}
                onChange={setNegativeCacheTtlSeconds}
                min={0}
                max={3600}
                step={15}
                unit="s"
              />
            </div>
            <div
              className="rounded-md border px-3 py-2.5"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <AppSwitch
                checked={streamingDownloadEnabled}
                onCheckedChange={setStreamingDownloadEnabled}
                label={t('proxyStream.label')}
                description={t('proxyStream.hint')}
              />
            </div>
          </div>
        )}

        {/* Format-Specific Advanced Settings on Create (RPM / APT / OHPM) */}
        {format === 'rpm' && (
          <div
            className="space-y-2 rounded-lg border p-3"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
          >
            <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
              {t('formatCfg.rpmTitle')}
            </div>
            <NumberInput
              label={t('formatCfg.rpmDepthLabel')}
              value={repodataDepth}
              onChange={(v) => {
                setRepodataDepth(v);
                setFormatConfigError('');
              }}
              min={RPM_REPODATA_DEPTH_MIN}
              max={RPM_REPODATA_DEPTH_MAX}
              step={1}
            />
            <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('formatCfg.rpmDepthHint')}
            </p>
          </div>
        )}

        {format === 'apt' && (
          <div
            className="space-y-2.5 rounded-lg border p-3"
            style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
          >
            <div className="text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
              {t('formatCfg.aptTitle')}
            </div>
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <NumberInput
                label={t('formatCfg.aptRefreshLabel')}
                value={aptRefreshSeconds}
                onChange={(v) => {
                  setAptRefreshSeconds(v);
                  if (v === 0) setAptValiditySeconds(0);
                  setFormatConfigError('');
                }}
                min={0}
                max={APT_REFRESH_MAX_SECONDS}
                step={3600}
                unit="s"
              />
              <NumberInput
                label={t('formatCfg.aptValidityLabel')}
                value={aptValiditySeconds}
                onChange={(v) => {
                  setAptValiditySeconds(v);
                  setFormatConfigError('');
                }}
                min={0}
                max={APT_VALIDITY_MAX_SECONDS}
                step={3600}
                unit="s"
                disabled={aptRefreshSeconds === 0}
              />
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              {APT_REFRESH_PRESETS.map((preset) => {
                const active = aptRefreshSeconds === preset.seconds;
                const label =
                  preset.key === 'off'
                    ? t('formatCfg.aptPresetOff')
                    : preset.key === '12h'
                      ? t('formatCfg.aptPreset12h')
                      : t('formatCfg.aptPreset24h');
                return (
                  <button
                    key={preset.key}
                    type="button"
                    onClick={() => {
                      setAptRefreshSeconds(preset.seconds);
                      if (preset.seconds === 0) setAptValiditySeconds(0);
                      setFormatConfigError('');
                    }}
                    className="cursor-pointer rounded border px-2 py-0.5 text-[11px] font-medium"
                    style={{
                      borderColor: active ? 'var(--accent)' : 'var(--border-subtle)',
                      backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-surface)',
                      color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
                    }}
                  >
                    {label}
                  </button>
                );
              })}
              {aptRefreshSeconds > 0 && aptValiditySeconds === 0 && (
                <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {t('formatCfg.aptAutoValidityNote', {
                    seconds: computeAptAutoValiditySeconds(aptRefreshSeconds),
                    hours: Math.round(computeAptAutoValiditySeconds(aptRefreshSeconds) / 3600),
                  })}
                </span>
              )}
            </div>
          </div>
        )}

        {format === 'ohpm' && (
          <div
            className="rounded-md border px-3 py-2 text-[11px] leading-relaxed"
            style={{
              backgroundColor: 'var(--status-info-bg)',
              borderColor: 'var(--status-info-border)',
              color: 'var(--status-info-text)',
            }}
          >
            {t('formatCfg.ohpmLoginNote', { name: name.trim() || '<repo>' })}
          </div>
        )}

        {type === 'group' && (
          <div className="space-y-1.5">
            <div className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('repos.fieldMembers')}
            </div>
            <p className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
              {t('repos.nestedGroupHint')}
            </p>
            {members.isError ? (
              <ErrorState compact error={members.error} onRetry={() => void members.refetch()} />
            ) : members.isPending ? (
              <ListSkeleton rows={2} />
            ) : (
              <GroupMemberOrderEditor
                eligibleMembers={eligibleMembers}
                memberIds={memberIds}
                onChange={setMemberIds}
              />
            )}
          </div>
        )}

        <div className="border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
          <AppSwitch
            checked={anonymousRead}
            onCheckedChange={setAnonymousRead}
            label={t('repos.fieldAnon')}
            description={t('repos.fieldAnonHint')}
          />
        </div>

        {(formatConfigError || createMut.isError) && (
          <div
            className="rounded-md border px-2.5 py-2 text-xs"
            style={{
              backgroundColor: 'var(--status-danger-bg)',
              borderColor: 'var(--status-danger-border)',
              color: 'var(--status-danger-text)',
            }}
          >
            {formatConfigError || createMut.error?.message}
          </div>
        )}

        <div className="flex justify-end gap-2 pt-2">
          <Button type="button" variant="secondary" onClick={() => onOpenChange(false)}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" variant="primary" disabled={createMut.isPending || (type === 'group' && !members.isSuccess)}>
            {createMut.isPending ? t('common.creating') : t('common.create')}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
