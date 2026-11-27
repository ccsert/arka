import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { ArrowRight, Search, X } from 'lucide-react';
import { listFormats, listRepositories } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { AppSelect } from '../components/ui/Select';
import { formatBytes, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function PublicPortalPage() {
  const { t } = useI18n();
  const [formatFilter, setFormatFilter] = useState('__all__');
  const [typeFilter, setTypeFilter] = useState<'all' | 'hosted' | 'proxy' | 'group'>('all');
  const [search, setSearch] = useState('');

  const formatsQuery = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const reposQuery = useQuery({
    queryKey: ['public-repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const allRepos = (reposQuery.data?.items ?? []).filter((r) => r.anonymousRead);
  const formatList = formatsQuery.data?.items ?? [];

  const countByFormat = useMemo(() => {
    const map = new Map<string, number>();
    for (const r of allRepos) {
      map.set(r.format, (map.get(r.format) ?? 0) + 1);
    }
    return map;
  }, [allRepos]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allRepos.filter((r) => {
      if (formatFilter !== '__all__' && r.format !== formatFilter) return false;
      if (typeFilter !== 'all' && r.type !== typeFilter) return false;
      if (!q) return true;
      return (
        r.name.toLowerCase().includes(q) ||
        r.format.toLowerCase().includes(q) ||
        (r.description ?? '').toLowerCase().includes(q)
      );
    });
  }, [allRepos, formatFilter, typeFilter, search]);

  const totalAssets = allRepos.reduce((sum, r) => sum + r.assetCount, 0);
  const totalBytes = allRepos.reduce((sum, r) => sum + r.totalBytes, 0);
  const hasFilters = formatFilter !== '__all__' || typeFilter !== 'all' || search.trim() !== '';

  return (
    <div>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-4 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('public.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('public.subtitle')}
          </p>
        </div>

        <div className="flex items-center gap-5 text-xs" style={{ color: 'var(--text-secondary)' }}>
          <span>
            <b className="tabular-nums font-semibold" style={{ color: 'var(--text-primary)' }}>
              {allRepos.length}
            </b>{' '}
            {t('public.statRepos')}
          </span>
          <span>
            <b className="tabular-nums font-semibold" style={{ color: 'var(--text-primary)' }}>
              {totalAssets}
            </b>{' '}
            {t('public.statAssets')}
          </span>
          <span className="tabular-nums font-medium" style={{ color: 'var(--text-primary)' }}>
            {formatBytes(totalBytes)}
          </span>
        </div>
      </div>

      {/* Crisp single-row filter bar */}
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
            onValueChange={setFormatFilter}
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
        </div>

        <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
          <span className="tabular-nums">
            {t('repos.showingCount', { shown: filtered.length, total: allRepos.length })}
          </span>
          {hasFilters && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setFormatFilter('__all__');
                setTypeFilter('all');
                setSearch('');
              }}
            >
              <X className="h-3 w-3" />
              {t('common.clearFilters')}
            </Button>
          )}
        </div>
      </div>

      {/* Full-bleed public repository rows */}
      {filtered.length === 0 ? (
        <div className="px-6 py-16 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('public.empty')}
        </div>
      ) : (
        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {filtered.map((repo) => {
            const fullUrl = `${window.location.origin}/repository/${repo.name}/`;
            return (
              <div
                key={repo.id}
                className="lin-row flex flex-wrap items-center justify-between gap-4 px-6 py-3"
                style={{ borderColor: 'var(--border-subtle)' }}
              >
                <div className="flex min-w-0 flex-1 items-center gap-3">
                  <FormatIcon format={repo.format} size="md" framed />
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <Link
                        to={`/public/repositories/${repo.id}`}
                        className="text-[13px] font-medium hover:underline"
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
                      <RepoTypeBadge type={repo.type} />
                    </div>
                    {repo.description && (
                      <p className="mt-0.5 truncate text-xs" style={{ color: 'var(--text-muted)' }}>
                        {repo.description}
                      </p>
                    )}
                  </div>
                </div>

                <div className="flex shrink-0 items-center gap-4">
                  <div
                    className="hidden items-center gap-1 rounded border px-2 py-0.5 font-mono text-[11px] lg:flex"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-secondary)',
                    }}
                  >
                    <span>/repository/{repo.name}/</span>
                    <CopyButton value={fullUrl} />
                  </div>

                  <div className="tabular-nums w-24 text-right text-xs" style={{ color: 'var(--text-muted)' }}>
                    {repo.assetCount} · {formatBytes(repo.totalBytes)}
                  </div>

                  <Link
                    to={`/public/repositories/${repo.id}`}
                    className="inline-flex items-center gap-1 text-xs font-medium transition-colors hover:underline"
                    style={{ color: 'var(--accent-text)' }}
                  >
                    {t('public.openRepo')}
                    <ArrowRight className="h-3 w-3" />
                  </Link>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
