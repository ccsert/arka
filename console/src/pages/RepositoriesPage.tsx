import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Globe, Plus, Search, Trash2, X } from 'lucide-react';
import {
  createRepository,
  deleteRepository,
  listFormats,
  listRepositories,
  listStoragePools,
} from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { GroupMemberOrderEditor } from '../components/ui/GroupMemberOrderEditor';
import { TextInput } from '../components/ui/Input';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { formatBytes, unwrap, unwrapVoid } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

const MIB = 1024 * 1024;

export function RepositoriesPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();

  const isAdmin = Boolean(principal?.authenticated && principal.role === 'admin');

  const [formatFilter, setFormatFilter] = useState(() => searchParams.get('format') || '__all__');
  const [typeFilter, setTypeFilter] = useState<'all' | 'hosted' | 'proxy' | 'group'>('all');
  const [accessFilter, setAccessFilter] = useState<'all' | 'public' | 'private'>('all');
  const [search, setSearch] = useState('');
  const [dialogOpen, setDialogOpen] = useState(() => isAdmin && searchParams.get('create') === '1');
  const [pendingDelete, setPendingDelete] = useState<{ id: string; name: string } | null>(null);

  useEffect(() => {
    const qpFormat = searchParams.get('format');
    if (qpFormat && qpFormat !== formatFilter) {
      setFormatFilter(qpFormat);
    }
    if (searchParams.get('create') === '1') {
      if (isAdmin) setDialogOpen(true);
      const next = new URLSearchParams(searchParams);
      next.delete('create');
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, isAdmin]);

  const handleFormatChange = (val: string) => {
    setFormatFilter(val);
    const next = new URLSearchParams(searchParams);
    if (val === '__all__') {
      next.delete('format');
    } else {
      next.set('format', val);
    }
    setSearchParams(next, { replace: true });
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

  const repos = useQuery({
    queryKey: ['repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const deleteMut = useMutation({
    mutationFn: async (id: string) => unwrapVoid(await deleteRepository({ path: { id } })),
    onSuccess: () => {
      setPendingDelete(null);
      toast.success(t('toast.deleted'));
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const allRepos = repos.data?.items ?? [];
  const formatList = formats.data?.items ?? [];

  const countByFormat = useMemo(() => {
    const map = new Map<string, number>();
    for (const r of allRepos) {
      map.set(r.format, (map.get(r.format) ?? 0) + 1);
    }
    return map;
  }, [allRepos]);

  const repoList = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allRepos.filter((r) => {
      if (formatFilter !== '__all__' && r.format !== formatFilter) return false;
      if (typeFilter !== 'all' && r.type !== typeFilter) return false;
      if (accessFilter === 'public' && !r.anonymousRead) return false;
      if (accessFilter === 'private' && r.anonymousRead) return false;
      if (!q) return true;
      return (
        r.name.toLowerCase().includes(q) ||
        r.format.toLowerCase().includes(q) ||
        r.type.toLowerCase().includes(q) ||
        (r.description ?? '').toLowerCase().includes(q)
      );
    });
  }, [allRepos, formatFilter, typeFilter, accessFilter, search]);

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
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('repos.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('repos.subtitle')}
          </p>
        </div>

        {isAdmin && (
          <Dialog.Root open={dialogOpen} onOpenChange={setDialogOpen}>
            <Dialog.Trigger asChild>
              <Button variant="primary" size="sm">
                <Plus className="h-3.5 w-3.5" />
                {t('repos.new')}
              </Button>
            </Dialog.Trigger>
            <CreateRepositoryDialog
              formats={formatList.map((f) => ({ name: f.name, displayName: f.displayName }))}
              pools={(poolsQuery.data?.items ?? []).map((p) => ({
                id: p.id,
                name: p.name,
                driver: p.driver,
                isDefault: p.isDefault,
              }))}
              existingRepos={allRepos}
              initialFormat={formatFilter !== '__all__' ? formatFilter : undefined}
              onCreated={() => {
                setDialogOpen(false);
                toast.success(t('toast.created'));
                void qc.invalidateQueries({ queryKey: ['repositories'] });
              }}
            />
          </Dialog.Root>
        )}
      </div>

      {/* Clean Single-Row Linear Filter Bar */}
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
            clearable
            placeholder={t('common.search')}
            leftIcon={<Search className="h-3.5 w-3.5" />}
            className="w-56 sm:w-64"
          />

          <AppSelect
            value={formatFilter}
            onValueChange={handleFormatChange}
            className="w-52"
            options={[
              { value: '__all__', label: `${t('common.allFormats')} (${allRepos.length})` },
              ...formatList.map((f) => ({
                value: f.name,
                label: `${f.displayName} (${countByFormat.get(f.name) ?? 0})`,
                icon: <FormatIcon format={f.name} size="sm" />,
              })),
            ]}
          />

          {/* Type segmented filter */}
          <div
            className="inline-flex rounded-md border p-0.5"
            style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
          >
            {(
              [
                { value: 'all', label: t('common.allTypes') },
                { value: 'hosted', label: t('common.hosted') },
                { value: 'proxy', label: t('common.proxy') },
                { value: 'group', label: t('common.group') },
              ] as const
            ).map((opt) => {
              const active = typeFilter === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  onClick={() => setTypeFilter(opt.value)}
                  className="h-6.5 cursor-pointer rounded px-2 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                    color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                  }}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>

          {/* Access segmented filter */}
          <div
            className="inline-flex rounded-md border p-0.5"
            style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
          >
            {(
              [
                { value: 'all', label: t('common.allAccess') },
                { value: 'public', label: t('common.public') },
                { value: 'private', label: t('common.private') },
              ] as const
            ).map((opt) => {
              const active = accessFilter === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  onClick={() => setAccessFilter(opt.value)}
                  className="h-6.5 cursor-pointer rounded px-2 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                    color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                  }}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>
        </div>

        <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
          <span className="tabular-nums">
            {t('repos.showingCount', { shown: repoList.length, total: allRepos.length })}
          </span>
          {hasActiveFilters && (
            <Button size="sm" variant="ghost" onClick={clearFilters}>
              <X className="h-3 w-3" />
              {t('common.clearFilters')}
            </Button>
          )}
        </div>
      </div>

      {/* Full-bleed Linear Table */}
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
              <th className="px-6 py-2.5">{t('repos.colName')}</th>
              <th className="px-4 py-2.5">{t('repos.colType')}</th>
              <th className="px-4 py-2.5">{t('repos.colAccess')}</th>
              <th className="px-4 py-2.5 text-right">{t('repos.colAssets')}</th>
              <th className="px-4 py-2.5">{t('repos.colSize')}</th>
              <th className="px-4 py-2.5">{t('repos.colEndpoint')}</th>
              {isAdmin && <th className="px-6 py-2.5 text-right">{t('repos.colActions')}</th>}
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {repoList.length === 0 ? (
              <tr>
                <td colSpan={isAdmin ? 7 : 6} className="px-6 py-12 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  {t('repos.empty')}
                </td>
              </tr>
            ) : (
              repoList.map((repo) => {
                const fullEndpoint = `${window.location.origin}/repository/${repo.name}/`;
                return (
                  <tr key={repo.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                    <td className="px-6 py-2.5">
                      <div className="flex items-center gap-2.5">
                        <FormatIcon format={repo.format} size="sm" />
                        <Link
                          to={`/repositories/${repo.id}`}
                          className="font-medium hover:underline"
                          style={{ color: 'var(--text-primary)' }}
                        >
                          {repo.name}
                        </Link>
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
                      </div>
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5">
                      <RepoTypeBadge type={repo.type} />
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5">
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
                                    ? '#f43f5e'
                                    : repo.quotaStatus === 'warning'
                                      ? '#f59e0b'
                                      : 'var(--accent)',
                              }}
                            />
                          </div>
                          <div className="flex items-center gap-1.5 text-[10px]">
                            <span>/ {formatBytes(repo.quotaBytes)}</span>
                            {repo.quotaStatus === 'warning' && (
                              <span className="font-medium text-amber-600 dark:text-amber-400">
                                {t('repos.quotaWarn')}
                              </span>
                            )}
                            {repo.quotaStatus === 'exceeded' && (
                              <span className="font-medium text-rose-600 dark:text-rose-400">
                                {t('repos.quotaExceeded')}
                              </span>
                            )}
                          </div>
                        </div>
                      )}
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5 font-mono text-xs" style={{ color: 'var(--text-muted)' }}>
                      <span className="inline-flex items-center gap-1">
                        <span>/repository/{repo.name}/</span>
                        <CopyButton value={fullEndpoint} />
                      </span>
                    </td>
                    {isAdmin && (
                      <td className="whitespace-nowrap px-6 py-2.5 text-right">
                        <button
                          type="button"
                          onClick={() => setPendingDelete({ id: repo.id, name: repo.name })}
                          className="cursor-pointer rounded p-1 transition-colors hover:bg-rose-500/12 hover:text-rose-500"
                          style={{ color: 'var(--text-muted)' }}
                          title={t('common.delete')}
                          aria-label={t('common.delete')}
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </td>
                    )}
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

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

function CreateRepositoryDialog({
  formats,
  pools,
  existingRepos,
  initialFormat,
  onCreated,
}: {
  formats: { name: string; displayName: string }[];
  pools: { id: string; name: string; driver: string; isDefault: boolean }[];
  existingRepos: { id: string; name: string; format: string; type: string }[];
  initialFormat?: string;
  onCreated: () => void;
}) {
  const { t } = useI18n();
  const [name, setName] = useState('');
  const [format, setFormat] = useState(initialFormat ?? formats[0]?.name ?? 'maven');
  const [type, setType] = useState<'hosted' | 'proxy' | 'group'>('hosted');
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
  const [memberIds, setMemberIds] = useState<string[]>([]);

  useEffect(() => {
    if (initialFormat) setFormat(initialFormat);
  }, [initialFormat]);

  const createMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await createRepository({
          body: {
            name,
            format,
            type,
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
                  }
                : undefined,
            memberIds: type === 'group' ? memberIds : undefined,
          },
        }),
      ),
    onSuccess: () => {
      setName('');
      setDescription('');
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
      setMemberIds([]);
      onCreated();
    },
  });

  const eligibleMembers = existingRepos.filter((r) => r.format === format && r.type !== 'group');

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    createMut.mutate();
  };

  return (
    <Dialog.Portal>
      <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
      <Dialog.Content className="lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-full max-w-md -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5">
        <div className="mb-4 flex items-center justify-between">
          <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
            {t('repos.dialogTitle')}
          </Dialog.Title>
          <Dialog.Close
            className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]"
            style={{ color: 'var(--text-muted)' }}
          >
            <X className="h-4 w-4" />
          </Dialog.Close>
        </div>

        <form onSubmit={handleSubmit} className="space-y-3.5">
          <div className="grid grid-cols-2 gap-3">
            <AppSelect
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
            </div>
          )}

          {type === 'group' && (
            <div>
              <label className="mb-1.5 block text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                {t('repos.fieldMembers')}
              </label>
              <GroupMemberOrderEditor
                eligibleMembers={eligibleMembers}
                memberIds={memberIds}
                onChange={setMemberIds}
              />
            </div>
          )}

          <div
            className="border-t pt-3"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <AppSwitch
              checked={anonymousRead}
              onCheckedChange={setAnonymousRead}
              label={t('repos.fieldAnon')}
              description={t('repos.fieldAnonHint')}
            />
          </div>

          {createMut.isError && (
            <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
              {createMut.error.message}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-2">
            <Dialog.Close asChild>
              <Button type="button" variant="secondary">
                {t('common.cancel')}
              </Button>
            </Dialog.Close>
            <Button type="submit" variant="primary" disabled={createMut.isPending}>
              {createMut.isPending ? t('common.creating') : t('common.create')}
            </Button>
          </div>
        </form>
      </Dialog.Content>
    </Dialog.Portal>
  );
}
