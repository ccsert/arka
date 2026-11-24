import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowRight,
  Check,
  Copy,
  Database,
  Globe,
  HardDrive,
  Layers,
  Package,
  Search,
} from 'lucide-react';
import { listFormats, listRepositories } from '../client/sdk.gen';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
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

  // Always scope this portal strictly to anonymously readable public repositories.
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
    setTimeout(() => setCopiedId(''), 1600);
  };

  return (
    <div className="space-y-6">
      {/* Hero Banner */}
      <section className="relative overflow-hidden rounded-2xl border border-blue-500/20 bg-gradient-to-br from-blue-600/12 via-cyan-500/8 to-emerald-500/10 p-6">
        <div className="relative z-10 flex flex-col gap-4 md:flex-row md:items-end md:justify-between">
          <div className="max-w-2xl">
            <div className="inline-flex items-center gap-1.5 rounded-full border border-blue-500/25 bg-blue-500/12 px-3 py-1 text-xs font-semibold text-blue-600 dark:text-blue-300">
              <Globe className="h-3.5 w-3.5" />
              {t('public.badge')}
            </div>
            <h1
              className="mt-3 text-2xl font-bold tracking-tight"
              style={{ color: 'var(--text-primary)' }}
            >
              {t('public.title')}
            </h1>
            <p className="mt-1.5 text-sm" style={{ color: 'var(--text-secondary)' }}>
              {t('public.subtitle')}
            </p>
          </div>
        </div>

        <div className="mt-5 grid grid-cols-2 gap-3 sm:grid-cols-4">
          <MiniStat icon={Database} color="#2563eb" label={t('public.statRepos')} value={String(allPublicRepos.length)} />
          <MiniStat icon={Layers} color="#059669" label={t('public.statAssets')} value={String(totalAssets)} />
          <MiniStat icon={HardDrive} color="#d97706" label={t('public.statSize')} value={formatBytes(totalBytes)} />
          <MiniStat icon={Package} color="#7c3aed" label={t('public.statFormats')} value={String(formatList.length)} />
        </div>
      </section>

      {/* Filters & Search */}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            onClick={() => setFormatFilter('')}
            className="cursor-pointer rounded-lg border px-3 py-1.5 text-xs font-medium transition-all"
            style={{
              backgroundColor: formatFilter === '' ? 'var(--accent)' : 'var(--bg-surface)',
              borderColor: formatFilter === '' ? 'var(--accent)' : 'var(--border-default)',
              color: formatFilter === '' ? '#ffffff' : 'var(--text-secondary)',
            }}
          >
            {t('common.allFormats')}
          </button>
          {formatList.map((f) => {
            const active = formatFilter === f.name;
            return (
              <button
                key={f.name}
                type="button"
                onClick={() => setFormatFilter(f.name)}
                className="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border px-2.5 py-1 text-xs font-medium transition-all"
                style={{
                  backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-surface)',
                  borderColor: active ? 'var(--accent)' : 'var(--border-default)',
                  color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
                }}
              >
                <FormatIcon format={f.name} size="sm" />
                <span>{f.displayName}</span>
              </button>
            );
          })}
        </div>

        <TextInput
          value={search}
          onChange={setSearch}
          clearable
          placeholder={t('common.search')}
          leftIcon={<Search className="h-3.5 w-3.5" />}
          className="w-full sm:w-64"
        />
      </div>

      {/* Repository Cards */}
      {filteredRepos.length === 0 ? (
        <div
          className="arka-surface rounded-2xl p-12 text-center text-sm"
          style={{ color: 'var(--text-muted)' }}
        >
          {t('public.empty')}
        </div>
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2 lg:grid-cols-3">
          {filteredRepos.map((repo) => (
            <div
              key={repo.id}
              className="arka-surface group flex flex-col justify-between rounded-xl p-4 transition-all hover:-translate-y-0.5"
            >
              <div>
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-center gap-2.5">
                    <FormatIcon format={repo.format} size="md" />
                    <div className="min-w-0">
                      <Link
                        to={`/public/repositories/${repo.id}`}
                        className="block truncate text-sm font-semibold transition-colors hover:text-blue-500"
                        style={{ color: 'var(--text-primary)' }}
                      >
                        {repo.name}
                      </Link>
                      <div className="mt-0.5 flex items-center gap-1.5">
                        <RepoTypeBadge type={repo.type} />
                        <AccessBadge anonymousRead={repo.anonymousRead} />
                      </div>
                    </div>
                  </div>
                </div>

                {repo.description && (
                  <p className="mt-3 line-clamp-2 text-xs" style={{ color: 'var(--text-muted)' }}>
                    {repo.description}
                  </p>
                )}

                <div
                  className="mt-3 flex items-center justify-between rounded-lg border px-2.5 py-1.5 font-mono text-[11px]"
                  style={{
                    backgroundColor: 'var(--bg-subtle)',
                    borderColor: 'var(--border-default)',
                    color: 'var(--text-secondary)',
                  }}
                >
                  <span className="truncate">/repository/{repo.name}/</span>
                  <button
                    type="button"
                    onClick={() => copyEndpoint(repo.id, repo.endpointUrl)}
                    className="ml-2 shrink-0 cursor-pointer rounded p-0.5 hover:text-blue-500"
                    title={t('common.copy')}
                  >
                    {copiedId === repo.id ? (
                      <Check className="h-3.5 w-3.5 text-emerald-500" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" />
                    )}
                  </button>
                </div>
              </div>

              <div
                className="mt-4 flex items-center justify-between border-t pt-3 text-xs"
                style={{ borderColor: 'var(--border-default)' }}
              >
                <div style={{ color: 'var(--text-muted)' }}>
                  <span className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {repo.assetCount}
                  </span>{' '}
                  {t('repos.colAssets')} · {formatBytes(repo.totalBytes)}
                </div>
                <Link
                  to={`/public/repositories/${repo.id}`}
                  className="inline-flex items-center gap-1 font-medium text-blue-600 hover:text-blue-500 dark:text-blue-400"
                >
                  {t('public.openRepo')}
                  <ArrowRight className="h-3.5 w-3.5" />
                </Link>
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

function MiniStat({
  icon: Icon,
  color,
  label,
  value,
}: {
  icon: typeof Database;
  color: string;
  label: string;
  value: string;
}) {
  return (
    <div className="arka-surface rounded-xl px-3.5 py-3">
      <div className="flex items-center justify-between">
        <span className="text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
          {label}
        </span>
        <Icon className="h-4 w-4" style={{ color }} />
      </div>
      <div className="mt-1 text-xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
        {value}
      </div>
    </div>
  );
}
