import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { ArrowRight, CheckCircle2, Database, HardDrive, Layers, Package } from 'lucide-react';
import { getOverview, listFormats } from '../client/sdk.gen';
import { FormatIcon, getFormatStyle } from '../components/ui/FormatIcon';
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

  const stats = overview.data;

  return (
    <div className="space-y-8">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-2xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('overview.title')}
          </h1>
          <p className="mt-1 text-sm" style={{ color: 'var(--text-muted)' }}>
            {t('overview.subtitle')}
          </p>
        </div>
        <Link
          to="/migrations"
          className="inline-flex items-center gap-1.5 rounded-lg bg-gradient-to-r from-blue-600 to-violet-600 px-4 py-2 text-xs font-semibold text-white shadow-sm shadow-blue-500/20 transition-all hover:opacity-95"
        >
          {t('overview.ctaMigrate')} <ArrowRight className="h-3.5 w-3.5" />
        </Link>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard
          icon={Database}
          accent="#2563eb"
          softBg="rgba(37, 99, 235, 0.12)"
          label={t('overview.statRepos')}
          value={String(stats?.repositories ?? 0)}
        />
        <StatCard
          icon={Package}
          accent="#7c3aed"
          softBg="rgba(124, 58, 237, 0.12)"
          label={t('overview.statArtifacts')}
          value={String(stats?.artifacts ?? 0)}
        />
        <StatCard
          icon={Layers}
          accent="#059669"
          softBg="rgba(5, 150, 105, 0.12)"
          label={t('overview.statAssets')}
          value={String(stats?.assets ?? 0)}
        />
        <StatCard
          icon={HardDrive}
          accent="#d97706"
          softBg="rgba(217, 119, 6, 0.12)"
          label={t('overview.statStorage')}
          value={formatBytes(stats?.totalBytes ?? 0)}
          sub={t('overview.uniqueBlobs', { count: stats?.uniqueBlobs ?? 0 })}
        />
      </div>

      <section className="space-y-4">
        <div>
          <h2 className="text-base font-semibold" style={{ color: 'var(--text-primary)' }}>
            {t('overview.formatsTitle')}
          </h2>
          <p className="text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('overview.formatsHint')}
          </p>
        </div>

        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {(formats.data?.items ?? []).map((fmt) => {
            const st = getFormatStyle(fmt.name);
            return (
              <div
                key={fmt.name}
                className="arka-surface relative overflow-hidden rounded-xl p-4 transition-all hover:-translate-y-0.5"
              >
                <div
                  className="absolute inset-x-0 top-0 h-0.5"
                  style={{ backgroundColor: st.accentHex }}
                />
                <div className="flex items-start justify-between gap-3">
                  <div className="flex items-center gap-3">
                    <FormatIcon format={fmt.name} size="lg" />
                    <div>
                      <div className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                        {fmt.displayName}
                      </div>
                      <span
                        className="mt-0.5 inline-block rounded px-1.5 py-0.5 font-mono text-[11px]"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          color: 'var(--text-secondary)',
                        }}
                      >
                        {fmt.name}
                      </span>
                    </div>
                  </div>
                </div>
                <p className="mt-3 text-xs leading-relaxed" style={{ color: 'var(--text-muted)' }}>
                  {fmt.description}
                </p>
                <div className="mt-3.5 flex flex-wrap gap-1.5 text-[11px]">
                  {fmt.capabilities.hosted && <CapabilityBadge label={t('common.hosted')} />}
                  {fmt.capabilities.proxy && <CapabilityBadge label={t('common.proxy')} />}
                  {fmt.capabilities.group && <CapabilityBadge label={t('common.group')} />}
                  {fmt.capabilities.nexusPathCompat && (
                    <CapabilityBadge label={t('overview.nexusCompat')} accent="blue" />
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </section>
    </div>
  );
}

function StatCard({
  icon: Icon,
  accent,
  softBg,
  label,
  value,
  sub,
}: {
  icon: typeof Database;
  accent: string;
  softBg: string;
  label: string;
  value: string;
  sub?: string;
}) {
  return (
    <div className="arka-surface rounded-xl p-4">
      <div className="flex items-center justify-between">
        <span className="text-xs font-medium" style={{ color: 'var(--text-muted)' }}>
          {label}
        </span>
        <span
          className="flex h-8 w-8 items-center justify-center rounded-lg"
          style={{ backgroundColor: softBg, color: accent }}
        >
          <Icon className="h-4 w-4" />
        </span>
      </div>
      <div
        className="mt-2.5 text-2xl font-bold tracking-tight"
        style={{ color: 'var(--text-primary)' }}
      >
        {value}
      </div>
      {sub && (
        <div className="mt-1 text-xs" style={{ color: 'var(--text-muted)' }}>
          {sub}
        </div>
      )}
    </div>
  );
}

function CapabilityBadge({
  label,
  accent = 'emerald',
}: {
  label: string;
  accent?: 'emerald' | 'blue';
}) {
  const cls =
    accent === 'blue'
      ? 'border-blue-500/25 bg-blue-500/12 text-blue-600 dark:text-blue-300'
      : 'border-emerald-500/25 bg-emerald-500/12 text-emerald-600 dark:text-emerald-300';
  return (
    <span className={`inline-flex items-center gap-1 rounded-full border px-2 py-0.5 font-medium ${cls}`}>
      <CheckCircle2 className="h-3 w-3" />
      {label}
    </span>
  );
}
