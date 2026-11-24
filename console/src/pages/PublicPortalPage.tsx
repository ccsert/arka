import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { Check, ChevronRight, Copy, Search } from 'lucide-react';
import { listFormats, listRepositories } from '../client/sdk.gen';
import { FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { formatBytes, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function PublicPortalPage() {
  const { t } = useI18n();
  const [formatFilter, setFormatFilter] = useState('');
  const [search, setSearch] = useState('');
  const [copiedId, setCopiedId] = useState('');

  const formatsQuery = useQuery({
    queryKey: ['public', 'formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const reposQuery = useQuery({
    queryKey: ['public', 'repositories', formatFilter],
    queryFn: async () =>
      unwrap(await listRepositories({ query: formatFilter ? { format: formatFilter } : undefined })),
  });

  const allPublicRepos = (reposQuery.data?.items ?? []).filter((r) => r.anonymousRead);
  const filteredRepos = allPublicRepos.filter((r) => {
    const q = search.trim().toLowerCase();
    if (!q) return true;
    return (
      r.name.toLowerCase().includes(q) ||
      r.format.toLowerCase().includes(q) ||
      r.description.toLowerCase().includes(q)
    );
  });

  const totalAssets = allPublicRepos.reduce((sum, r) => sum + r.assetCount, 0);
  const totalBytes = allPublicRepos.reduce((sum, r) => sum + r.totalBytes, 0);
  const formatList = formatsQuery.data?.items ?? [];

  const copyEndpoint = (id: string, url: string) => {
    void navigator.clipboard.writeText(url);
    setCopiedId(id);
    setTimeout(() => setCopiedId(''), 1500);
  };

  return (
    <div>
      {/* Clean flat header — zero gradient hero banner */}
      <div
        className="flex flex-wrap items-end justify-between gap-4 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('public.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('public.subtitle')}
          </p>
        </div>

        <div className="tabular-nums flex items-center gap-5 text-xs" style={{ color: 'var(--text-muted)' }}>
          <span>
            <b style={{ color: 'var(--text-primary)' }}>{allPublicRepos.length}</b> {t('public.statRepos')}
          </span>
          <span>
            <b style={{ color: 'var(--text-primary)' }}>{totalAssets}</b> {t('public.statAssets')}
          </span>
          <span>
            <b style={{ color: 'var(--text-primary)' }}>{formatBytes(totalBytes)}</b>
          </span>
        </div>
      </div>

      {/* Filter toolbar */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-2.5"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="flex flex-wrap items-center gap-1">
          <FilterTab active={formatFilter === ''} onClick={() => setFormatFilter('')}>
            {t('common.allFormats')}
          </FilterTab>
          {formatList.map((f) => (
            <FilterTab
              key={f.name}
              active={formatFilter === f.name}
              onClick={() => setFormatFilter(f.name)}
            >
              <FormatIcon format={f.name} size="sm" />
              <span>{f.displayName}</span>
            </FilterTab>
          ))}
        </div>

        <TextInput
          value={search}
          onChange={setSearch}
          clearable
          placeholder={t('common.search')}
          leftIcon={<Search className="h-3.5 w-3.5" />}
          className="w-full sm:w-60"
        />
      </div>

      {/* High-density repository rows */}
      {filteredRepos.length === 0 ? (
        <div className="px-6 py-14 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('public.empty')}
        </div>
      ) : (
        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {filteredRepos.map((repo) => (
            <div
              key={repo.id}
              className="lin-row flex flex-wrap items-center justify-between gap-4 px-6 py-3"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <div className="flex min-w-0 flex-1 items-center gap-3">
                <FormatIcon format={repo.format} size="md" />
                <div className="min-w-0">
                  <div className="flex items-center gap-2.5">
                    <Link
                      to={`/public/repositories/${repo.id}`}
                      className="truncate text-[13px] font-semibold transition-colors hover:underline"
                      style={{ color: 'var(--text-primary)' }}
                    >
                      {repo.name}
                    </Link>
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
                  className="hidden items-center gap-1.5 rounded border px-2 py-0.5 font-mono text-[11px] lg:flex"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-subtle)',
                    color: 'var(--text-secondary)',
                  }}
                >
                  <span>/repository/{repo.name}/</span>
                  <button
                    type="button"
                    onClick={() => copyEndpoint(repo.id, repo.endpointUrl)}
                    className="cursor-pointer p-0.5 hover:opacity-75"
                    title={t('common.copy')}
                  >
                    {copiedId === repo.id ? (
                      <Check className="h-3 w-3 text-emerald-500" />
                    ) : (
                      <Copy className="h-3 w-3" />
                    )}
                  </button>
                </div>

                <span className="tabular-nums w-24 text-right text-xs" style={{ color: 'var(--text-muted)' }}>
                  {repo.assetCount} · {formatBytes(repo.totalBytes)}
                </span>

                <Link
                  to={`/public/repositories/${repo.id}`}
                  className="inline-flex items-center gap-0.5 text-xs font-medium transition-colors hover:underline"
                  style={{ color: 'var(--accent-text)' }}
                >
                  {t('public.openRepo')}
                  <ChevronRight className="h-3.5 w-3.5" />
                </Link>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function FilterTab({
  active,
  onClick,
  children,
}: {
  active: boolean;
  onClick: () => void;
  children: React.ReactNode;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md px-2.5 text-xs font-medium transition-colors"
      style={{
        backgroundColor: active ? 'var(--bg-active)' : 'transparent',
        color: active ? 'var(--text-primary)' : 'var(--text-muted)',
      }}
    >
      {children}
    </button>
  );
}
