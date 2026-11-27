import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import {
  ArrowLeftRight,
  ArrowRight,
  Compass,
  HardDrive,
  ListChecks,
  Plus,
  Search,
  Server,
} from 'lucide-react';
import { getOverview, getReadiness, listFormats, listRepositories } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { ErrorState } from '../components/ui/ErrorState';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { formatBytes, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

export function OverviewPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const isAdmin = principal?.role === 'admin';

  const overview = useQuery({
    queryKey: ['overview'],
    queryFn: async () => unwrap(await getOverview()),
  });

  const formats = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const repos = useQuery({
    queryKey: ['repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const ready = useQuery({
    queryKey: ['ready'],
    retry: false,
    staleTime: 15_000,
    queryFn: async () => unwrap(await getReadiness()),
  });

  const stats = overview.data;
  const formatList = formats.data?.items ?? [];
  const repoList = repos.data?.items ?? [];

  const hostedCount = repoList.filter((r) => r.type === 'hosted').length;
  const proxyCount = repoList.filter((r) => r.type === 'proxy').length;
  const groupCount = repoList.filter((r) => r.type === 'group').length;
  const publicCount = repoList.filter((r) => r.anonymousRead).length;
  const privateCount = repoList.length - publicCount;

  const repoCountByFormat = new Map<string, number>();
  for (const r of repoList) {
    repoCountByFormat.set(r.format, (repoCountByFormat.get(r.format) ?? 0) + 1);
  }

  const activeRepos = [...repoList]
    .sort((a, b) => b.assetCount - a.assetCount || b.totalBytes - a.totalBytes || a.name.localeCompare(b.name))
    .slice(0, 8);

  return (
    <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('overview.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('overview.subtitle')}
          </p>
        </div>

        {isAdmin && (
          <div className="flex items-center gap-2">
            <Link to="/migrations">
              <Button variant="secondary" size="sm">
                <ArrowLeftRight className="h-3.5 w-3.5" />
                {t('overview.ctaMigrate')}
              </Button>
            </Link>
            <Link to="/repositories?create=1">
              <Button variant="primary" size="sm">
                <Plus className="h-3.5 w-3.5" />
                {t('repos.new')}
              </Button>
            </Link>
          </div>
        )}
      </div>

      {/* 4-KPI Hairline Strip */}
      <div
        className="grid grid-cols-2 divide-y lg:grid-cols-4 lg:divide-x lg:divide-y-0"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <KpiCell
          label={t('overview.statRepos')}
          value={stats ? String(stats.repositories) : '—'}
          sub={`${hostedCount} ${t('common.hosted')} · ${proxyCount} ${t('common.proxy')} · ${groupCount} ${t('common.group')}`}
        />
        <KpiCell
          label={t('overview.statArtifacts')}
          value={stats ? String(stats.artifacts) : '—'}
          sub={`${formatList.length} ${t('public.statFormats')}`}
        />
        <KpiCell
          label={t('overview.statAssets')}
          value={stats ? String(stats.assets) : '—'}
          sub={`${publicCount} ${t('common.public')} · ${privateCount} ${t('common.private')}`}
        />
        <KpiCell
          label={t('overview.statStorage')}
          value={stats ? formatBytes(stats.totalBytes) : '—'}
          sub={stats ? t('overview.uniqueBlobs', { count: stats.uniqueBlobs }) : ''}
        />
      </div>

      {/* Main 2-column Operational Workspace */}
      <div
        className="grid grid-cols-1 divide-y lg:grid-cols-12 lg:divide-x lg:divide-y-0"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        {/* Left: Active Repositories */}
        <section className="lg:col-span-8" style={{ borderColor: 'var(--border-subtle)' }}>
          <div
            className="flex items-center justify-between border-b px-6 py-2.5"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('overview.activeReposTitle')}
            </span>
            <Link
              to="/repositories"
              className="inline-flex items-center gap-1 text-xs font-medium transition-colors hover:underline"
              style={{ color: 'var(--accent-text)' }}
            >
              <span>
                {t('common.viewAll')} ({repoList.length})
              </span>
              <ArrowRight className="h-3 w-3" />
            </Link>
          </div>

          {repos.isError ? (
            <ErrorState compact error={repos.error} onRetry={() => void repos.refetch()} />
          ) : activeRepos.length === 0 ? (
            <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
              {repos.isLoading ? t('common.loading') : t('repos.empty')}
            </div>
          ) : (
            <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {activeRepos.map((repo) => {
                const endpoint = `${window.location.origin}/repository/${repo.name}/`;
                return (
                  <div
                    key={repo.id}
                    className="lin-row flex flex-wrap items-center justify-between gap-3 px-6 py-2.5"
                    style={{ borderColor: 'var(--border-subtle)' }}
                  >
                    <div className="flex min-w-0 items-center gap-2.5">
                      <FormatIcon format={repo.format} size="sm" />
                      <Link
                        to={`/repositories/${repo.id}`}
                        className="truncate text-[13px] font-medium hover:underline"
                        style={{ color: 'var(--text-primary)' }}
                      >
                        {repo.name}
                      </Link>
                      <RepoTypeBadge type={repo.type} />
                      <AccessBadge anonymousRead={repo.anonymousRead} />
                    </div>

                    <div className="flex shrink-0 items-center gap-4 text-xs">
                      <span
                        className="hidden items-center gap-1 font-mono text-[11px] xl:inline-flex"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        <span>/repository/{repo.name}/</span>
                        <CopyButton value={endpoint} />
                      </span>
                      <span className="tabular-nums w-12 text-right" style={{ color: 'var(--text-secondary)' }}>
                        {repo.assetCount}
                      </span>
                      <span className="tabular-nums w-16 text-right" style={{ color: 'var(--text-muted)' }}>
                        {formatBytes(repo.totalBytes)}
                      </span>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </section>

        {/* Right: Cluster Health & Quick Actions */}
        <aside className="divide-y lg:col-span-4" style={{ borderColor: 'var(--border-subtle)' }}>
          {/* Cluster Health */}
          <div style={{ borderColor: 'var(--border-subtle)' }}>
            <div
              className="flex items-center justify-between border-b px-5 py-2.5"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <span className="inline-flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <Server className="h-3.5 w-3.5" />
                {t('overview.clusterStatusTitle')}
              </span>
              {isAdmin && (
                <Link
                  to="/platform"
                  className="text-xs font-medium hover:underline"
                  style={{ color: 'var(--accent-text)' }}
                >
                  {t('nav.platform')}
                </Link>
              )}
            </div>
            <div className="space-y-2.5 px-5 py-4 text-xs">
              {ready.isError ? (
                <ErrorState
                  compact
                  error={ready.error}
                  title={t('platform.readinessNotReady')}
                  onRetry={() => void ready.refetch()}
                />
              ) : ready.data ? (
                <>
                  <div className="flex items-center justify-between">
                    <span className="truncate font-mono text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                      {ready.data.replicaId}
                    </span>
                    <span
                      className="inline-flex items-center gap-1.5 rounded border px-1.5 py-0.5 text-[10px] font-medium"
                      style={
                        ready.data.status === 'ready'
                          ? {
                              borderColor: 'var(--status-success-border)',
                              backgroundColor: 'var(--status-success-bg)',
                              color: 'var(--status-success-text)',
                            }
                          : {
                              borderColor: 'var(--status-danger-border)',
                              backgroundColor: 'var(--status-danger-bg)',
                              color: 'var(--status-danger-text)',
                            }
                      }
                    >
                      <span
                        className="h-1.5 w-1.5 rounded-full"
                        style={{
                          backgroundColor:
                            ready.data.status === 'ready'
                              ? 'var(--status-success-base)'
                              : 'var(--status-danger-base)',
                        }}
                      />
                      v{ready.data.version}
                    </span>
                  </div>
                  <div className="grid grid-cols-2 gap-2">
                    {(ready.data.checks ?? []).map((chk) => (
                      <div
                        key={chk.name}
                        className="rounded-md border px-2.5 py-2"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                        }}
                      >
                        <div className="flex items-center justify-between">
                          <span className="font-mono text-[11px] font-medium" style={{ color: 'var(--text-primary)' }}>
                            {chk.name}
                          </span>
                          <span className="tabular-nums text-[10px]" style={{ color: 'var(--text-muted)' }}>
                            {chk.latencyMs}ms
                          </span>
                        </div>
                        <div
                          className="mt-0.5 flex items-center gap-1 text-[10px]"
                          style={{
                            color: chk.status === 'ok' ? 'var(--status-success-text)' : 'var(--status-danger-text)',
                          }}
                        >
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{
                              backgroundColor:
                                chk.status === 'ok' ? 'var(--status-success-base)' : 'var(--status-danger-base)',
                            }}
                          />
                          <span>{chk.status === 'ok' ? t('common.healthy') : chk.message}</span>
                        </div>
                      </div>
                    ))}
                  </div>
                </>
              ) : (
                <div style={{ color: 'var(--text-muted)' }}>{t('common.loading')}</div>
              )}
            </div>
          </div>

          {/* Quick Actions */}
          <div style={{ borderColor: 'var(--border-subtle)' }}>
            <div
              className="border-b px-5 py-2.5 text-xs font-medium"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-secondary)',
              }}
            >
              {t('overview.quickActionsTitle')}
            </div>
            <div className="grid grid-cols-2 gap-2 p-4">
              <QuickLink to="/search" icon={Search} label={t('nav.search')} />
              {isAdmin && <QuickLink to="/jobs" icon={ListChecks} label={t('nav.jobs')} />}
              {isAdmin && <QuickLink to="/storage-pools" icon={HardDrive} label={t('nav.storagePools')} />}
              <QuickLink to="/public" icon={Compass} label={t('nav.publicBrowse')} />
            </div>
          </div>
        </aside>
      </div>

      {/* Compact 26-Format Interactive Ecosystem Matrix */}
      <section style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="flex flex-wrap items-center justify-between gap-2 border-b px-6 py-2.5"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <div className="flex items-center gap-2">
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('overview.formatsTitle')}
            </span>
            <span
              className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-surface)',
                color: 'var(--text-muted)',
              }}
            >
              {formatList.length}
            </span>
          </div>
          <span className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
            {t('overview.formatsHint')}
          </span>
        </div>

        <div className="grid grid-cols-2 gap-2 p-5 sm:grid-cols-3 md:grid-cols-4 xl:grid-cols-5">
          {formatList.map((fmt) => {
            const count = repoCountByFormat.get(fmt.name) ?? 0;
            return (
              <Link
                key={fmt.name}
                to={`/repositories?format=${encodeURIComponent(fmt.name)}`}
                className="group flex items-center justify-between gap-2 rounded-md border px-3 py-2.5 transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)]"
                style={{
                  backgroundColor: 'var(--bg-surface)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <div className="flex min-w-0 items-center gap-2.5">
                  <FormatIcon format={fmt.name} size="md" />
                  <div className="min-w-0">
                    <div
                      className="truncate text-xs font-medium"
                      style={{ color: 'var(--text-primary)' }}
                      title={fmt.displayName}
                    >
                      {fmt.displayName}
                    </div>
                    <div className="truncate font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                      {fmt.name}
                    </div>
                  </div>
                </div>
                <span
                  className="tabular-nums shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium"
                  style={{
                    backgroundColor: count > 0 ? 'var(--accent-soft)' : 'var(--bg-subtle)',
                    color: count > 0 ? 'var(--accent-text)' : 'var(--text-muted)',
                  }}
                >
                  {count}
                </span>
              </Link>
            );
          })}
        </div>
      </section>
    </div>
  );
}

function KpiCell({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
      <div className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div
        className="tabular-nums mt-1 text-[26px] font-semibold tracking-tight"
        style={{ color: 'var(--text-primary)' }}
      >
        {value}
      </div>
      {sub && (
        <div className="mt-1 truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {sub}
        </div>
      )}
    </div>
  );
}

function QuickLink({
  to,
  icon: Icon,
  label,
}: {
  to: string;
  icon: typeof Search;
  label: string;
}) {
  return (
    <Link
      to={to}
      className="flex items-center gap-2 rounded-md border px-3 py-2 text-xs font-medium transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--bg-hover)]"
      style={{
        backgroundColor: 'var(--bg-surface)',
        borderColor: 'var(--border-subtle)',
        color: 'var(--text-primary)',
      }}
    >
      <Icon className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
      <span className="truncate">{label}</span>
    </Link>
  );
}
