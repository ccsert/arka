import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { ArrowRight, Check } from 'lucide-react';
import { getOverview, listFormats, listRepositories } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { AccessBadge, FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { formatBytes, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function OverviewPage() {
  const { t } = useI18n();

  const overview = useQuery({
    queryKey: ['overview'],
    queryFn: async () => unwrap(await getOverview()),
  });

  const formats = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const repos = useQuery({
    queryKey: ['repositories', 'overview'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const stats = overview.data;

  return (
    <div>
      {/* Page header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('overview.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('overview.subtitle')}
          </p>
        </div>
        <Link to="/migrations">
          <Button variant="primary" size="sm">
            {t('overview.ctaMigrate')}
            <ArrowRight className="h-3.5 w-3.5" />
          </Button>
        </Link>
      </div>

      {/* Hairline metric strip — zero floating card clutter */}
      <div
        className="grid grid-cols-2 divide-y border-b sm:grid-cols-4 sm:divide-x sm:divide-y-0"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <MetricCell label={t('overview.statRepos')} value={String(stats?.repositories ?? 0)} />
        <MetricCell label={t('overview.statArtifacts')} value={String(stats?.artifacts ?? 0)} />
        <MetricCell label={t('overview.statAssets')} value={String(stats?.assets ?? 0)} />
        <MetricCell
          label={t('overview.statStorage')}
          value={formatBytes(stats?.totalBytes ?? 0)}
          sub={t('overview.uniqueBlobs', { count: stats?.uniqueBlobs ?? 0 })}
        />
      </div>

      {/* Format plugins table — clean hairline rows */}
      <section className="border-b" style={{ borderColor: 'var(--border-subtle)' }}>
        <div
          className="flex items-center justify-between border-b px-6 py-2.5"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            {t('overview.formatsTitle')}
          </span>
          <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
            /api/v1/formats · {(formats.data?.items ?? []).length}
          </span>
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {(formats.data?.items ?? []).map((fmt) => (
            <div
              key={fmt.name}
              className="lin-row flex flex-wrap items-center justify-between gap-4 px-6 py-3"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <div className="flex min-w-0 items-center gap-3">
                <FormatIcon format={fmt.name} size="md" />
                <div className="min-w-0">
                  <div className="flex items-center gap-2">
                    <span className="text-[13px] font-medium" style={{ color: 'var(--text-primary)' }}>
                      {fmt.displayName}
                    </span>
                    <span
                      className="rounded px-1.5 py-0.5 font-mono text-[11px]"
                      style={{ backgroundColor: 'var(--bg-subtle)', color: 'var(--text-muted)' }}
                    >
                      {fmt.name}
                    </span>
                  </div>
                  <p className="mt-0.5 truncate text-xs" style={{ color: 'var(--text-muted)' }}>
                    {fmt.description}
                  </p>
                </div>
              </div>

              <div className="flex shrink-0 items-center gap-3 text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                {fmt.capabilities.hosted && <CapFlag label={t('common.hosted')} />}
                {fmt.capabilities.proxy && <CapFlag label={t('common.proxy')} />}
                {fmt.capabilities.group && <CapFlag label={t('common.group')} />}
                {fmt.capabilities.nexusPathCompat && <CapFlag label="Nexus /repository/*" />}
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* Active repositories quick list */}
      <section>
        <div
          className="flex items-center justify-between border-b px-6 py-2.5"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <span className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
            {t('repos.title')}
          </span>
          <Link
            to="/repositories"
            className="text-xs font-medium transition-colors hover:underline"
            style={{ color: 'var(--accent-text)' }}
          >
            {t('repos.title')} →
          </Link>
        </div>

        <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {(repos.data?.items ?? []).slice(0, 8).map((repo) => (
            <Link
              key={repo.id}
              to={`/repositories/${repo.id}`}
              className="lin-row flex items-center justify-between gap-4 px-6 py-2.5 text-[13px]"
              style={{ borderColor: 'var(--border-subtle)' }}
            >
              <div className="flex min-w-0 items-center gap-2.5">
                <FormatIcon format={repo.format} size="sm" />
                <span className="truncate font-medium" style={{ color: 'var(--text-primary)' }}>
                  {repo.name}
                </span>
                <span className="hidden font-mono text-xs sm:inline" style={{ color: 'var(--text-muted)' }}>
                  /repository/{repo.name}/
                </span>
              </div>
              <div className="flex shrink-0 items-center gap-4">
                <RepoTypeBadge type={repo.type} />
                <AccessBadge anonymousRead={repo.anonymousRead} />
                <span className="tabular-nums w-16 text-right text-xs" style={{ color: 'var(--text-muted)' }}>
                  {repo.assetCount} · {formatBytes(repo.totalBytes)}
                </span>
              </div>
            </Link>
          ))}
        </div>
      </section>
    </div>
  );
}

function MetricCell({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
      <div className="text-xs" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div
        className="tabular-nums mt-1 text-xl font-semibold tracking-tight"
        style={{ color: 'var(--text-primary)' }}
      >
        {value}
      </div>
      {sub && (
        <div className="mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {sub}
        </div>
      )}
    </div>
  );
}

function CapFlag({ label }: { label: string }) {
  return (
    <span className="inline-flex items-center gap-1">
      <Check className="h-3 w-3 text-emerald-500" />
      <span>{label}</span>
    </span>
  );
}
