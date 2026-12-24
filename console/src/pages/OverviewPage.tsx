import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import {
  Activity,
  AlertTriangle,
  ArrowLeftRight,
  ArrowRight,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  ListChecks,
  Plus,
  ScrollText,
  Server,
  ShieldAlert,
} from 'lucide-react';
import {
  getOverview,
  getReadiness,
  listAuditEvents,
  listFormats,
  getJobSummary,
} from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { ErrorState } from '../components/ui/ErrorState';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { PageHeader } from '../components/ui/PageHeader';
import { StatusBadge } from '../components/ui/StatusBadge';
import {
  categoryTone,
  extractAuditSummary,
  getCategoryLabelKey,
  normalizeAuditOutcome,
  resolveActionMeta,
} from '../lib/auditCatalog';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { formatRegistryVersion } from '../lib/buildVersion';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

export function OverviewPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const navigate = useNavigate();
  const isAdmin = principal?.role === 'admin';
  const [showAllFormats, setShowAllFormats] = useState(false);

  const overview = useQuery({
    queryKey: ['overview', principal?.userId ?? principal?.username, principal?.role],
    enabled: Boolean(principal?.authenticated),
    queryFn: async () => unwrap(await getOverview()),
  });

  const formats = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const repos = useRepositoryDirectory();

  const ready = useQuery({
    queryKey: ['ready'],
    retry: false,
    staleTime: 15_000,
    queryFn: async () => unwrap(await getReadiness()),
  });

  const jobsQuery = useQuery({
    queryKey: ['jobs', 'summary'],
    enabled: isAdmin,
    staleTime: 15_000,
    queryFn: async () => unwrap(await getJobSummary()),
  });

  const auditsQuery = useQuery({
    queryKey: ['overview', 'audits'],
    enabled: isAdmin,
    staleTime: 15_000,
    queryFn: async () => unwrap(await listAuditEvents({ query: { limit: 5 } })),
  });

  const stats = overview.isSuccess && (isAdmin || overview.data.scoped) ? overview.data : undefined;
  const scoped = !isAdmin || Boolean(stats?.scoped);
  const formatList = formats.data?.items ?? [];
  const repoList = (repos.isSuccess ? repos.data.items ?? [] : []).filter((repo) =>
    !scoped || (repo.online && repo.allowedActions?.includes('read')),
  );

  const hostedCount = repoList.filter((r) => r.type === 'hosted').length;
  const proxyCount = repoList.filter((r) => r.type === 'proxy').length;
  const groupCount = repoList.filter((r) => r.type === 'group').length;
  const publicCount = repoList.filter((r) => r.anonymousRead).length;
  const privateCount = repoList.length - publicCount;

  const repoById = useMemo(() => new Map(repoList.map((r) => [r.id, r])), [repoList]);

  const repoCountByFormat = useMemo(() => {
    const m = new Map<string, number>();
    for (const r of repoList) {
      m.set(r.format, (m.get(r.format) ?? 0) + 1);
    }
    return m;
  }, [repoList]);

  const activeFormats = useMemo(
    () =>
      formatList
        .filter((f) => (repoCountByFormat.get(f.name) ?? 0) > 0)
        .sort(
          (a, b) =>
            (repoCountByFormat.get(b.name) ?? 0) - (repoCountByFormat.get(a.name) ?? 0) ||
            a.displayName.localeCompare(b.displayName),
        ),
    [formatList, repoCountByFormat],
  );

  const COMPACT_FORMAT_LIMIT = 10;
  const compactFormats = activeFormats.slice(0, COMPACT_FORMAT_LIMIT);
  const visibleFormats = showAllFormats ? formatList : compactFormats;
  const hasMoreFormats = formatList.length > compactFormats.length;

  const activeRepos = useMemo(
    () =>
      [...repoList]
        .sort((a, b) => b.assetCount - a.assetCount || b.totalBytes - a.totalBytes || a.name.localeCompare(b.name))
        .slice(0, 8),
    [repoList],
  );

  const jobStats = jobsQuery.data;

  // Quota & operational alerts
  const repoAlerts = useMemo(() => {
    const alerts: Array<{
      id: string;
      repoId: string;
      repoName: string;
      tone: 'danger' | 'warning';
      badge: string;
      detail: string;
    }> = [];
    for (const r of repoList) {
      if (!r.usageRestricted && r.quotaBytes > 0 && r.quotaStatus === 'exceeded') {
        alerts.push({
          id: `${r.id}-exceeded`,
          repoId: r.id,
          repoName: r.name,
          tone: 'danger',
          badge: t('overview.alertQuotaExceeded'),
          detail: `${formatBytes(r.totalBytes)} / ${formatBytes(r.quotaBytes)} (${Math.round(r.quotaUsagePercent)}%)`,
        });
      } else if (!r.usageRestricted && r.quotaBytes > 0 && r.quotaStatus === 'warning') {
        alerts.push({
          id: `${r.id}-warning`,
          repoId: r.id,
          repoName: r.name,
          tone: 'warning',
          badge: t('overview.alertQuotaWarning'),
          detail: `${formatBytes(r.totalBytes)} / ${formatBytes(r.quotaBytes)} (${Math.round(r.quotaUsagePercent)}%)`,
        });
      }
      if (!r.online) {
        alerts.push({
          id: `${r.id}-offline`,
          repoId: r.id,
          repoName: r.name,
          tone: 'warning',
          badge: t('overview.alertRepoOffline'),
          detail: `${r.format} · ${r.type}`,
        });
      }
    }
    return alerts;
  }, [repoList, t]);

  const recentAudits = auditsQuery.data?.items ?? [];

  return (
    <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
      <PageHeader
        bordered={false}
        title={t('overview.title')}
        subtitle={t(scoped ? 'overview.scopedSubtitle' : 'overview.subtitle')}
        actions={
          isAdmin ? (
            <>
              <Button variant="secondary" size="sm" onClick={() => navigate('/migrations')}>
                <ArrowLeftRight className="h-3.5 w-3.5" />
                {t('overview.ctaMigrate')}
              </Button>
              <Button variant="primary" size="sm" onClick={() => navigate('/repositories?create=1')}>
                <Plus className="h-3.5 w-3.5" />
                {t('repos.new')}
              </Button>
            </>
          ) : undefined
        }
      />

      {overview.isError && <ErrorState compact error={overview.error} onRetry={() => void overview.refetch()} />}

      {/* 4-KPI Hairline Strip */}
      <div
        className="grid grid-cols-2 divide-y lg:grid-cols-4 lg:divide-x lg:divide-y-0"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <KpiCell
          label={t(scoped ? 'overview.visibleRepos' : 'overview.statRepos')}
          value={stats ? stats.repositories.toLocaleString() : '—'}
          sub={`${hostedCount.toLocaleString()} ${t('common.hosted')} · ${proxyCount.toLocaleString()} ${t('common.proxy')} · ${groupCount.toLocaleString()} ${t('common.group')}`}
        />
        <KpiCell
          label={t('overview.statArtifacts')}
          value={stats ? stats.artifacts.toLocaleString() : '—'}
          sub={`${activeFormats.length} / ${formatList.length} ${t('public.statFormats')}`}
        />
        <KpiCell
          label={t('overview.statAssets')}
          value={stats ? stats.assets.toLocaleString() : '—'}
          sub={`${publicCount.toLocaleString()} ${t('common.public')} · ${privateCount.toLocaleString()} ${t('common.private')}`}
        />
        <KpiCell
          label={t(scoped ? 'overview.visibleStorage' : 'overview.statStorage')}
          value={stats ? formatBytes(stats.totalBytes) : '—'}
          sub={stats ? t('overview.uniqueBlobs', { count: stats.uniqueBlobs.toLocaleString() }) : ''}
        />
      </div>

      {/* Compact Active Format Distribution Strip */}
      <section className="px-4 py-3.5 md:px-6" style={{ borderColor: 'var(--border-subtle)' }}>
        <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
              {t('overview.activeFormatsTitle')}
            </span>
            <span
              className="tabular-nums rounded border px-1.5 py-0.25 font-mono text-[10px]"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-subtle)',
                color: 'var(--text-muted)',
              }}
            >
              {activeFormats.length} / {formatList.length}
            </span>
            <span className="hidden text-[11px] sm:inline" style={{ color: 'var(--text-muted)' }}>
              · {t('overview.activeFormatsHint')}
            </span>
          </div>

          {hasMoreFormats && (
            <button
              type="button"
              onClick={() => setShowAllFormats((v) => !v)}
              className="inline-flex cursor-pointer items-center gap-1 rounded px-2 py-1 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
              style={{ color: 'var(--accent-text)' }}
            >
              <span>
                {showAllFormats
                  ? t('overview.collapseFormats')
                  : t('overview.expandAllFormats', { count: formatList.length })}
              </span>
              {showAllFormats ? (
                <ChevronUp className="h-3.5 w-3.5" />
              ) : (
                <ChevronDown className="h-3.5 w-3.5" />
              )}
            </button>
          )}
        </div>

        {visibleFormats.length === 0 ? (
          <div className="py-1 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('overview.noActiveFormats')}
          </div>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {visibleFormats.map((fmt) => {
              const count = repoCountByFormat.get(fmt.name) ?? 0;
              return (
                <Link
                  key={fmt.name}
                  to={`/repositories?format=${encodeURIComponent(fmt.name)}`}
                  className="inline-flex items-center gap-2 rounded-md border py-1 pr-2 pl-1.5 text-xs transition-[background-color,border-color,transform] duration-100 hover:border-[var(--border-hover)] hover:bg-[var(--bg-hover)] active:scale-[0.985]"
                  style={{
                    backgroundColor: 'var(--bg-surface)',
                    borderColor: count > 0 ? 'var(--border-strong)' : 'var(--border-subtle)',
                    boxShadow: count > 0 ? 'var(--shadow-btn-secondary)' : undefined,
                    opacity: count > 0 ? 1 : 0.7,
                  }}
                >
                  <FormatIcon format={fmt.name} size="sm" framed />
                  <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                    {fmt.displayName}
                  </span>
                  <span
                    className="tabular-nums rounded px-1.5 py-0.25 font-mono text-[10px] font-medium"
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
        )}
      </section>

      {/* Main 2-column SRE Operations Workspace */}
      <div
        className="grid grid-cols-1 divide-y lg:grid-cols-12 lg:divide-x lg:divide-y-0"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        {/* Left: Active Repositories & Recent Audits */}
        <div className="divide-y lg:col-span-7" style={{ borderColor: 'var(--border-subtle)' }}>
          <section style={{ borderColor: 'var(--border-subtle)' }}>
            <div
              className="flex items-center justify-between border-b px-4 py-2.5 md:px-6"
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
                      className="lin-row flex flex-nowrap items-center justify-between gap-3 px-4 py-2.5 md:px-6"
                      style={{ borderColor: 'var(--border-subtle)' }}
                    >
                      <div className="flex min-w-0 flex-1 items-center gap-2">
                        <span className="shrink-0">
                          <FormatIcon format={repo.format} size="sm" framed />
                        </span>
                        <Link
                          to={`/repositories/${repo.id}`}
                          className="min-w-0 truncate text-[13px] font-medium hover:underline"
                          style={{ color: 'var(--text-primary)' }}
                          title={repo.name}
                        >
                          {repo.name}
                        </Link>
                        <span className="shrink-0">
                          <RepoTypeBadge type={repo.type} />
                        </span>
                        <span className="hidden shrink-0 sm:inline-flex">
                          <AccessBadge anonymousRead={repo.anonymousRead} />
                        </span>
                      </div>

                      <div className="flex shrink-0 items-center gap-3 text-xs">
                        <span
                          className="hidden max-w-[200px] items-center gap-1 font-mono text-[11px] xl:inline-flex"
                          style={{ color: 'var(--text-muted)' }}
                        >
                          <span className="truncate">/repository/{repo.name}/</span>
                          <CopyButton value={endpoint} />
                        </span>
                        <span className="tabular-nums whitespace-nowrap text-right" style={{ color: 'var(--text-secondary)' }}>
                          {repo.usageRestricted ? (repo.online ? t('repos.partial') : '—') : repo.assetCount.toLocaleString()}
                        </span>
                        <span className="tabular-nums w-16 text-right" style={{ color: 'var(--text-muted)' }}>
                          {repo.usageRestricted ? '—' : formatBytes(repo.totalBytes)}
                        </span>
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </section>

          {/* Recent Key Audit Activity (Admin-only) */}
          {isAdmin && (
            <section style={{ borderColor: 'var(--border-subtle)' }}>
              <div
                className="flex items-center justify-between border-b px-4 py-2.5 md:px-6"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <span className="inline-flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <ScrollText className="h-3.5 w-3.5" />
                  {t('overview.recentAuditsTitle')}
                </span>
                <Link
                  to="/audits"
                  className="inline-flex items-center gap-1 text-xs font-medium transition-colors hover:underline"
                  style={{ color: 'var(--accent-text)' }}
                >
                  <span>{t('common.viewAll')}</span>
                  <ArrowRight className="h-3 w-3" />
                </Link>
              </div>

              {auditsQuery.isError ? (
                <ErrorState compact error={auditsQuery.error} onRetry={() => void auditsQuery.refetch()} />
              ) : recentAudits.length === 0 ? (
                <div className="px-6 py-8 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                  {auditsQuery.isLoading ? t('common.loading') : t('overview.recentAuditsEmpty')}
                </div>
              ) : (
                <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {recentAudits.map((ev) => {
                    const matchedRepo =
                      ev.resourceType === 'repository'
                        ? repoById.get(ev.resourceId)
                        : ev.resourceId?.startsWith('repository:')
                          ? repoById.get(ev.resourceId.slice('repository:'.length))
                          : undefined;
                    const meta = resolveActionMeta(ev.action);
                    const actionLabel = meta.labelKey
                      ? t(meta.labelKey)
                      : ev.action.replace(/[._]/g, ' ');
                    const outcome = normalizeAuditOutcome(ev.outcome);
                    const summary = extractAuditSummary(ev, { t, repoById });
                    return (
                      <div
                        key={ev.id}
                        className="lin-row flex flex-nowrap items-center justify-between gap-2.5 px-4 py-2.5 text-xs md:px-6"
                        style={{ borderColor: 'var(--border-subtle)' }}
                      >
                        <div className="flex min-w-0 flex-1 items-center gap-2 overflow-hidden">
                          <StatusBadge tone={outcome.tone} variant="dot" className="shrink-0">
                            {t(outcome.labelKey)}
                          </StatusBadge>
                          <StatusBadge tone={categoryTone(meta.category)} dot={false} className="hidden shrink-0 xl:inline-flex">
                            {t(getCategoryLabelKey(meta.category))}
                          </StatusBadge>
                          <span
                            className="min-w-0 truncate font-medium"
                            style={{ color: 'var(--text-primary)' }}
                            title={ev.action}
                          >
                            {actionLabel}
                          </span>
                          <span className="shrink-0" style={{ color: 'var(--text-muted)' }}>·</span>
                          <span className="shrink-0 truncate max-w-24" style={{ color: 'var(--text-secondary)' }} title={ev.actor}>{ev.actor}</span>
                          {matchedRepo ? (
                            <Link
                              to={`/repositories/${matchedRepo.id}`}
                              className="hidden min-w-0 truncate text-[11px] font-medium hover:underline xl:inline"
                              style={{ color: 'var(--accent-text)' }}
                            >
                              {matchedRepo.name}
                            </Link>
                          ) : summary.resourceName && summary.resourceName !== '—' ? (
                            <span
                              className="hidden min-w-0 truncate text-[11px] xl:inline"
                              style={{ color: 'var(--text-muted)' }}
                              title={`${ev.resourceType}:${ev.resourceId}`}
                            >
                              {summary.resourceName}
                            </span>
                          ) : null}
                        </div>
                        <span className="tabular-nums shrink-0 whitespace-nowrap text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {formatDate(ev.createdAt)}
                        </span>
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          )}
        </div>

        {/* Right: SRE Telemetry — Cluster Runtime, Job Queue, Alerts */}
        <aside className="divide-y lg:col-span-5" style={{ borderColor: 'var(--border-subtle)' }}>
          {/* 1. Cluster & Storage Runtime */}
          <section style={{ borderColor: 'var(--border-subtle)' }}>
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
                  className="inline-flex items-center gap-1 text-xs font-medium hover:underline"
                  style={{ color: 'var(--accent-text)' }}
                >
                  <span>{t('nav.platform')}</span>
                  <ArrowRight className="h-3 w-3" />
                </Link>
              )}
            </div>
            <div className="space-y-3 px-5 py-4 text-xs">
              {ready.isError ? (
                <ErrorState
                  compact
                  error={ready.error}
                  title={t('platform.readinessNotReady')}
                  onRetry={() => void ready.refetch()}
                />
              ) : ready.data ? (
                <>
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <div className="truncate font-mono text-[12px] font-medium" style={{ color: 'var(--text-primary)' }}>
                        {ready.data.replicaId}
                      </div>
                      <div className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        Arka {formatRegistryVersion(ready.data.version)}
                      </div>
                    </div>
                    <StatusBadge tone={ready.data.status === 'ready' ? 'success' : 'danger'}>
                      {ready.data.status === 'ready'
                        ? t('platform.readinessReady')
                        : t('platform.readinessNotReady')}
                    </StatusBadge>
                  </div>
                  <div className="grid grid-cols-2 gap-2">
                    {(ready.data.checks ?? []).map((chk) => (
                      <div
                        key={chk.name}
                        className="rounded-md border px-3 py-2"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                        }}
                      >
                        <div className="flex items-center justify-between">
                          <span className="font-mono text-[11px] font-medium" style={{ color: 'var(--text-primary)' }}>
                            {chk.name}
                          </span>
                          <span className="tabular-nums font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                            {chk.latencyMs}ms
                          </span>
                        </div>
                        <div
                          className="mt-1 flex items-center gap-1.5 text-[11px]"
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
                          <span className="truncate">{chk.status === 'ok' ? t('common.healthy') : chk.message}</span>
                        </div>
                      </div>
                    ))}
                  </div>
                </>
              ) : (
                <div style={{ color: 'var(--text-muted)' }}>{t('common.loading')}</div>
              )}
            </div>
          </section>

          {/* 2. Async Job Queue Health (Admin-only) */}
          {isAdmin && (
            <section style={{ borderColor: 'var(--border-subtle)' }}>
              <div
                className="flex items-center justify-between border-b px-5 py-2.5"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <span className="inline-flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                  <ListChecks className="h-3.5 w-3.5" />
                  {t('overview.jobsHealthTitle')}
                </span>
                <Link
                  to="/jobs"
                  className="inline-flex items-center gap-1 text-xs font-medium hover:underline"
                  style={{ color: 'var(--accent-text)' }}
                >
                  <span>{t('nav.jobs')}</span>
                  <ArrowRight className="h-3 w-3" />
                </Link>
              </div>
              <div className="space-y-3 px-5 py-4 text-xs">
                {jobsQuery.isError ? (
                  <ErrorState compact error={jobsQuery.error} onRetry={() => void jobsQuery.refetch()} />
                ) : jobStats ? (
                  <>
                    <div className="grid grid-cols-2 gap-2 xl:grid-cols-4">
                      <MiniMetric
                        label={t('overview.jobsRunning')}
                        value={jobStats.running}
                        accent={jobStats.running > 0 ? 'var(--status-info-text)' : undefined}
                      />
                      <MiniMetric
                        label={t('overview.jobsPending')}
                        value={jobStats.queued}
                        accent={jobStats.queued > 0 ? 'var(--status-warning-text)' : undefined}
                      />
                      <MiniMetric
                        label={t('overview.jobsFailed')}
                        value={jobStats.openFailures}
                        accent={jobStats.openFailures > 0 ? 'var(--status-danger-text)' : undefined}
                      />
                      <MiniMetric
                        label={t('overview.jobsDone')}
                        value={jobStats.succeeded}
                        accent={jobStats.succeeded > 0 ? 'var(--status-success-text)' : undefined}
                      />
                    </div>
                    {jobStats.openFailures > 0 ? (
                      <Link
                        to="/jobs?attention=open"
                        className="flex items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs font-medium transition-colors"
                        style={{
                          backgroundColor: 'var(--status-danger-bg)',
                          borderColor: 'var(--status-danger-border)',
                          color: 'var(--status-danger-text)',
                        }}
                      >
                        <span className="inline-flex items-center gap-1.5">
                          <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                          {t('overview.jobsAlertBanner', { count: jobStats.openFailures })}
                        </span>
                        <ArrowRight className="h-3 w-3 shrink-0" />
                      </Link>
                    ) : (
                      <div className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        <Activity className="h-3.5 w-3.5" style={{ color: 'var(--status-success-base)' }} />
                        <span>{t('overview.jobsAllClear')}</span>
                      </div>
                    )}
                    {jobStats.acknowledgedFailures > 0 && (
                      <Link to="/jobs?attention=acknowledged" className="inline-flex items-center gap-1 text-[var(--text-muted)] hover:underline">
                        {t('overview.jobsArchived', { count: jobStats.acknowledgedFailures })}
                        <ArrowRight className="h-3 w-3" />
                      </Link>
                    )}
                  </>
                ) : <div role="status" className="text-[var(--text-muted)]">{t('common.loading')}</div>}
              </div>
            </section>
          )}

          {/* 3. Security & Quota Alerts Summary */}
          <section style={{ borderColor: 'var(--border-subtle)' }}>
            <div
              className="flex items-center justify-between border-b px-5 py-2.5"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
              }}
            >
              <span className="inline-flex items-center gap-1.5 text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
                <ShieldAlert className="h-3.5 w-3.5" />
                {t('overview.alertsTitle')}
              </span>
              {repoAlerts.length > 0 && (
                <StatusBadge tone="danger" dot={false}>
                  {repoAlerts.length}
                </StatusBadge>
              )}
            </div>
            <div className="px-5 py-4 text-xs">
              {repos.isError ? <ErrorState compact error={repos.error} onRetry={() => void repos.refetch()} />
              : !repos.isSuccess ? t('common.loading') : repoAlerts.length === 0 ? (
                <div
                  className="flex items-center gap-2 rounded-md border px-3 py-2.5"
                  style={{
                    backgroundColor: 'var(--status-success-bg)',
                    borderColor: 'var(--status-success-border)',
                    color: 'var(--status-success-text)',
                  }}
                >
                  <CheckCircle2 className="h-4 w-4 shrink-0" />
                  <span className="font-medium">{t(scoped ? 'overview.visibleAlerts' : 'overview.alertsAllClear')}</span>
                </div>
              ) : (
                <div className="space-y-2">
                  {repoAlerts.slice(0, 6).map((al) => (
                    <Link
                      key={al.id}
                      to={`/repositories/${al.repoId}`}
                      className="flex items-center justify-between gap-2 rounded-md border px-3 py-2 transition-colors hover:bg-[var(--bg-hover)]"
                      style={{
                        backgroundColor: 'var(--bg-surface)',
                        borderColor: 'var(--border-subtle)',
                      }}
                    >
                      <div className="min-w-0">
                        <div className="truncate font-medium" style={{ color: 'var(--text-primary)' }}>
                          {al.repoName}
                        </div>
                        <div className="tabular-nums font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {al.detail}
                        </div>
                      </div>
                      <StatusBadge tone={al.tone} dot={false}>
                        {al.badge}
                      </StatusBadge>
                    </Link>
                  ))}
                </div>
              )}
            </div>
          </section>
        </aside>
      </div>
    </div>
  );
}

function KpiCell({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="px-4 py-4 md:px-6" style={{ borderColor: 'var(--border-subtle)' }}>
      <div className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div
        className="tabular-nums mt-1.5 text-[26px] leading-8 font-semibold tracking-[-0.025em]"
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

function MiniMetric({
  label,
  value,
  accent,
}: {
  label: string;
  value: number;
  accent?: string;
}) {
  return (
    <div
      className="rounded-md border px-2.5 py-2"
      style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
    >
      <div className="truncate text-[10px]" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div
        className="tabular-nums mt-0.5 text-base font-semibold"
        style={{ color: accent ?? 'var(--text-primary)' }}
      >
        {value}
      </div>
    </div>
  );
}
