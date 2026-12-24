import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { BarChart3, ChevronLeft, ChevronRight, ScanLine } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { getRepositoryLicenseCompliance } from '../../client/sdk.gen';
import type { RepositoryLicenseCompliance, RepositoryLicenseViolation } from '../../client/types.gen';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { Button } from '../ui/Button';
import { AppSelect } from '../ui/Select';
import { StatusBadge } from '../ui/StatusBadge';
import { LicenseOutcomeBadge, LicenseTerms } from './LicenseControls';
import { licenseOutcomes } from './licenseModel';

const pageSize = 4;
const filters = ['attention', 'all', ...licenseOutcomes] as const;
type OutcomeFilter = (typeof filters)[number];

export function LicenseCompliancePanel({ repoId, activeExemptions }: { repoId: string; activeExemptions?: number }) {
  const { t } = useI18n();
  const [filter, setFilter] = useState<OutcomeFilter>('attention');
  const [offset, setOffset] = useState(0);
  const query = useQuery({
    queryKey: ['repository', repoId, 'security', 'license-compliance', filter, offset],
    placeholderData: keepPreviousData,
    retry: false,
    queryFn: async () => unwrap(await getRepositoryLicenseCompliance({ path: { id: repoId }, query: { limit: pageSize, offset, top: 6, outcome: filter } })),
  });
  const total = query.data?.total;
  useEffect(() => {
    if (total !== undefined && !query.isPlaceholderData && offset > 0 && offset >= total) {
      setOffset(Math.floor(Math.max(total - 1, 0) / pageSize) * pageSize);
    }
  }, [offset, query.isPlaceholderData, total]);

  return (
    <section aria-label={t('license.overview')} className="min-w-0 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
      <header className="flex min-w-0 flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-4 py-3">
        <h3 className="flex items-center gap-2 text-sm font-semibold text-[var(--text-primary)]">
          <ScanLine className="size-4 shrink-0 text-[var(--accent-text)]" />{t('license.overview')}
        </h3>
        {query.data && <StatusBadge tone="neutral" dot={false}>{t(`license.${query.data.mode}`)}</StatusBadge>}
      </header>
      {query.isPending && <p role="status" className="px-4 py-4 text-sm text-[var(--text-secondary)]">{t('common.loading')}</p>}
      {query.isError && <div role="alert" className="flex flex-wrap items-center gap-2 px-4 py-4 text-sm text-[var(--status-danger-text)]">
        {t('license.summaryError')} <Button variant="secondary" size="sm" onClick={() => void query.refetch()}>{t('license.retry')}</Button>
      </div>}
      {query.data && <LicenseComplianceContent data={query.data} repoId={repoId} activeExemptions={activeExemptions}
        filter={filter} offset={offset} busy={query.isFetching} onFilter={(value) => { setFilter(value); setOffset(0); }} onOffset={setOffset} />}
    </section>
  );
}

export function LicenseComplianceContent({ data, repoId, activeExemptions, filter, offset, busy, onFilter, onOffset }: {
  data: RepositoryLicenseCompliance;
  repoId: string;
  activeExemptions?: number;
  filter: OutcomeFilter;
  offset: number;
  busy: boolean;
  onFilter: (filter: OutcomeFilter) => void;
  onOffset: (offset: number) => void;
}) {
  const { t, locale } = useI18n();
  const number = new Intl.NumberFormat(locale);
  const percent = new Intl.NumberFormat(locale, { style: 'percent', maximumFractionDigits: 1 });
  const distribution = data.licenseDistribution ?? [];
  const largest = Math.max(distribution[0]?.assetCount ?? 0, 1);
  const items = data.items ?? [];
  const metrics = [
    { label: t('license.scanned'), value: number.format(data.scannedAssetCount) },
    { label: t('license.hits'), value: number.format(data.auditViolationCount + data.blockedCount) },
    { label: t('license.unknownAssets'), value: number.format(data.unknownAssetCount), note: percent.format(data.unknownRate) },
    { label: t('license.activeExemptions'), value: activeExemptions === undefined ? '—' : number.format(activeExemptions) },
  ];
  return (
    <>
      <dl className="grid grid-cols-2 gap-px border-b border-[var(--border-subtle)] bg-[var(--border-subtle)] sm:grid-cols-4">
        {metrics.map((metric) => <div key={metric.label} className="flex min-w-0 flex-col justify-between bg-[var(--bg-surface)] px-3.5 py-3">
          <dt className="text-[11px] font-medium leading-tight text-[var(--text-secondary)]">{metric.label}</dt>
          <dd className="mt-2 flex flex-wrap items-baseline gap-x-1.5 tabular-nums">
            <span className="text-xl leading-none font-semibold tracking-tight text-[var(--text-primary)]">{metric.value}</span>
            {metric.note && <span className="text-[11px] text-[var(--text-secondary)]">{metric.note}</span>}
          </dd>
        </div>)}
      </dl>
      <section className="border-b border-[var(--border-subtle)] px-4 py-3">
        <h4 className="mb-2.5 flex items-center gap-2 text-xs font-semibold text-[var(--text-primary)]">
          <BarChart3 className="size-4 text-[var(--accent-text)]" />{t('license.distribution')}
        </h4>
        {distribution.length ? (
          <ul className="space-y-1.5">
            {distribution.map((item) => (
              <li key={item.licenseExpression} className="grid grid-cols-[minmax(0,1.3fr)_minmax(32px,1fr)_auto] items-center gap-2.5 sm:gap-3">
                <code className="text-[11px] text-[var(--text-primary)] [overflow-wrap:anywhere]">{item.licenseExpression}</code>
                <span aria-hidden="true" className="h-1.5 overflow-hidden rounded-full bg-[var(--bg-active)]">
                  <span className="block h-full rounded-full bg-[var(--accent)]" style={{ width: `${(item.assetCount / largest) * 100}%` }} />
                </span>
                <span className="min-w-5 text-right text-xs text-[var(--text-secondary)] tabular-nums">{number.format(item.assetCount)}</span>
              </li>
            ))}
          </ul>
        ) : <p className="text-xs text-[var(--text-secondary)]">{t('license.emptyDistribution')}</p>}
      </section>
      <section aria-busy={busy}>
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-4 py-2.5">
          <h4 className="text-xs font-semibold text-[var(--text-primary)]">{t('license.assets')}</h4>
          <AppSelect value={filter} ariaLabel={t('license.outcome')} onValueChange={(value) => {
            const selected = filters.find((option) => option === value);
            if (selected) onFilter(selected);
          }} options={filters.map((value) => ({ value, label: t(`license.${value}`) }))} />
        </div>
        {items.length ? <ul className="divide-y divide-[var(--border-subtle)]">
          {items.map((item) => <RepositoryLicenseRow key={item.assetId} item={item} repoId={repoId} />)}
        </ul> : <p className="px-4 py-3 text-xs text-[var(--text-secondary)]">{t('license.noAssets')}</p>}
        {offset < data.total && <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] px-4 py-2">
          <span className="text-xs text-[var(--text-secondary)] tabular-nums">
            {t('license.pages', { start: number.format(offset + 1), end: number.format(Math.min(offset + pageSize, data.total)), total: number.format(data.total) })}
          </span>
          <div className="flex gap-1">
            <Button size="sm" variant="secondary" aria-label={t('license.previous')} disabled={busy || offset === 0}
              onClick={() => onOffset(Math.max(0, offset - pageSize))}><ChevronLeft className="size-4" /></Button>
            <Button size="sm" variant="secondary" aria-label={t('license.next')} disabled={busy || offset + pageSize >= data.total}
              onClick={() => onOffset(offset + pageSize)}><ChevronRight className="size-4" /></Button>
          </div>
        </div>}
      </section>
    </>
  );
}

function RepositoryLicenseRow({ item, repoId }: { item: RepositoryLicenseViolation; repoId: string }) {
  const { t } = useI18n();
  const search = new URLSearchParams({ path: item.assetPath });
  if (item.sourceRepoId !== repoId) search.set('licenseRepo', repoId);
  const violations = item.violations ?? [];
  const components = [...new Set(violations.map((v) => v.componentName || t('license.componentMissing')))];
  const terms = [...new Set([...(item.licenseExpressions ?? []), ...violations.map((v) => v.licenseExpression).filter(Boolean)])];
  return (
    <li className="grid min-w-0 gap-1.5 px-4 py-2">
      <div className="flex flex-wrap items-start justify-between gap-x-2 gap-y-1">
        <Link to={`/repositories/${item.sourceRepoId}?${search}`}
          className="min-w-0 rounded-sm font-mono text-xs leading-5 font-semibold text-[var(--accent-text)] underline-offset-2 [overflow-wrap:anywhere] hover:underline focus-visible:outline-2 focus-visible:outline-[var(--accent)]">{item.assetPath}</Link>
        <LicenseOutcomeBadge outcome={item.outcome} />
      </div>
      <LicenseTerms terms={terms} />
      {!!components.length && <p className="text-[11px] leading-4 text-[var(--text-secondary)] [overflow-wrap:anywhere]">
        {components.slice(0, 3).join(' · ')}
        {components.length > 3 ? ` · ${t('license.moreComponents', { count: components.length - 3 })}` : ''}
      </p>}
    </li>
  );
}
