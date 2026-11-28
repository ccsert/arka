import { useState } from 'react';
import { ShieldCheck } from 'lucide-react';
import type { AssetLicenseAssessment, ComponentLicense } from '../../client/types.gen';
import { useI18n } from '../../lib/i18n';
import { LicenseOutcomeBadge, LicenseSegments } from './LicenseControls';
import { componentLicenseOutcome, type LicenseOutcome } from './licenseModel';

const filters = ['all', 'onlyViolations', 'onlyUnknown'] as const;
type ComponentFilter = (typeof filters)[number];

export function AssetLicenseDetails({ assessment }: { assessment: AssetLicenseAssessment }) {
  const { t, locale } = useI18n();
  const [filter, setFilter] = useState<ComponentFilter>('all');
  const components = (assessment.components ?? []).map((component) => ({
    component,
    outcome: componentLicenseOutcome(component, assessment),
  }));
  const visible = components.filter(({ component, outcome }) => filter === 'all' ||
    (filter === 'onlyUnknown' ? component.isUnknown : outcome === 'blocked' || outcome === 'audit_violation'));

  return (
    <section aria-label={t('license.componentLicenses')} className="@container mb-4 min-w-0 rounded-lg border border-[var(--border-subtle)] bg-[var(--bg-surface)]">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-[var(--border-subtle)] px-3 py-2.5">
        <h3 className="flex items-center gap-2 text-[13px] font-semibold text-[var(--text-primary)]">
          <ShieldCheck className="size-4 shrink-0 text-[var(--accent-text)]" />{t('license.componentLicenses')}
        </h3>
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs text-[var(--text-secondary)] tabular-nums">{t('license.componentCount', { count: assessment.componentCount.toLocaleString(locale) })}</span>
          <LicenseOutcomeBadge outcome={assessment.outcome} />
        </div>
      </div>
      {!assessment.hasEvidence ? <p className="px-3 py-3 text-xs text-[var(--text-secondary)]">{t('license.noEvidence')}</p> : (
        <>
          <div className="border-b border-[var(--border-subtle)] px-3 py-2">
            <div className="w-fit max-w-full">
              <LicenseSegments label={t('license.filterComponents')} value={filter} options={filters.map((value) => ({ value, label: t(`license.${value}`) }))} onChange={setFilter} />
            </div>
          </div>
          {visible.length ? (
            <table role="table" className="block w-full border-collapse text-left text-xs @min-[640px]:table">
              <thead className="sr-only @min-[640px]:not-sr-only @min-[640px]:table-header-group">
                <tr className="border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
                  <th scope="col" className="w-[22%] px-3 py-2 font-medium">{t('license.component')}</th>
                  <th scope="col" className="w-[25%] px-2 py-2 font-medium">{t('license.purl')}</th>
                  <th scope="col" className="w-[17%] px-2 py-2 font-medium">{t('license.raw')}</th>
                  <th scope="col" className="w-[17%] px-2 py-2 font-medium">{t('license.normalized')}</th>
                  <th scope="col" className="whitespace-nowrap px-2 py-2 font-medium">{t('license.outcome')}</th>
                </tr>
              </thead>
              <tbody className="block divide-y divide-[var(--border-subtle)] @min-[640px]:table-row-group">
                {visible.map(({ component, outcome }, index) => <LicenseComponentRow key={`${component.purl}-${component.normalizedExpression}-${index}`} row={component} outcome={outcome} />)}
              </tbody>
            </table>
          ) : <p className="px-3 py-3 text-xs text-[var(--text-secondary)]">{t('license.noComponents')}</p>}
        </>
      )}
    </section>
  );
}

function LicenseComponentRow({ row, outcome }: { row: ComponentLicense; outcome: LicenseOutcome }) {
  const { t } = useI18n();
  const values = [
    [t('license.purl'), row.purl], [t('license.raw'), row.rawExpression], [t('license.normalized'), row.normalizedExpression],
  ] as const;
  return (
    <tr role="row" className="grid min-w-0 grid-cols-2 gap-2 px-3 py-2.5 @min-[640px]:table-row">
      <th role="rowheader" scope="row" className="col-span-2 min-w-0 font-medium text-[var(--text-primary)] [overflow-wrap:anywhere] @min-[640px]:px-3 @min-[640px]:py-2.5 @min-[640px]:align-top">
        {row.componentName || '—'}
        {row.componentVersion && <span className="ml-1.5 font-mono text-[11px] text-[var(--text-secondary)]">{row.componentVersion}</span>}
      </th>
      {values.map(([label, value], index) => <td role="cell" key={label} className={`min-w-0 @min-[640px]:px-2 @min-[640px]:py-2.5 @min-[640px]:align-top ${index === 0 ? 'col-span-2' : ''}`}>
        <span className="block text-[11px] text-[var(--text-secondary)] @min-[640px]:hidden">{label}</span>
        <code className="text-[11px] text-[var(--text-primary)] [overflow-wrap:anywhere]">{value || '—'}</code>
      </td>)}
      <td role="cell" className="col-span-2 @min-[640px]:px-2 @min-[640px]:py-2.5 @min-[640px]:align-top">
        <LicenseOutcomeBadge outcome={outcome} />
      </td>
    </tr>
  );
}
