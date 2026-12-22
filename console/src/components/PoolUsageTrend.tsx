import { useState } from 'react';
import type { StoragePoolUsage } from '../client/types.gen';
import { formatBytes } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { poolTrend } from '../lib/poolTrend';
import { AppSelect } from './ui/Select';

const note = 'text-[11px] text-[var(--text-muted)]';
const cell = 'whitespace-nowrap px-2 py-1.5 text-right first:text-left';

export function PoolUsageTrend({ usage }: { usage: StoragePoolUsage }) {
  const { t } = useI18n();
  const [days, setDays] = useState(30);
  const [highlight, setHighlight] = useState('');
  const { points, records, samples, first, last, delta, peak, totals } = poolTrend(usage.history ?? [], usage.measuredAt, days);
  const focus = samples.find((r) => r.day === highlight) ?? last;
  return <div className="space-y-3">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div>
        <p className="text-xs font-medium">{delta === undefined ? t('capacity.firstSample') : t('capacity.delta', {
          change: (delta > 0 ? '+' : delta < 0 ? '−' : '') + formatBytes(Math.abs(delta)),
          start: first?.day ?? '', end: last?.day ?? '',
        })}</p>
        <p className={note + ' mt-1'}>{t('capacity.gaps', { count: samples.length })}</p>
      </div>
      <AppSelect ariaLabel={t('capacity.period')} value={String(days)} onValueChange={(v) => { setDays(Number(v)); setHighlight(''); }}
        options={[7, 30].map((n) => ({ value: String(n), label: t('capacity.days', { count: n }) }))} />
    </div>
    {samples.length > 1 && <div className="space-y-1.5" onMouseLeave={() => setHighlight('')}>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-[11px] tabular-nums">
        <span>{focus?.day} UTC</span>
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-sm bg-[var(--accent)]" />
          {t('pools.usagePhysical')} {formatBytes(focus?.registeredBytes ?? 0)}</span>
        <span className="inline-flex items-center gap-1.5"><span className="size-2 rounded-sm bg-[var(--text-muted)]" />
          {t('pools.usageColLogical')} {formatBytes(focus?.logicalBytes ?? 0)}</span>
      </div>
      <div aria-hidden className="flex h-24 items-stretch gap-px border-y border-[var(--border-subtle)]">
        {points.map(({ day, record }) => <div key={day} onMouseEnter={() => setHighlight(day)}
          className={`flex flex-1 items-end justify-center gap-px ${day === focus?.day ? 'bg-[var(--accent-soft)]' : ''}`}>
          {record?.sampledAt ? <>
            <span className="w-1/3 max-w-4 rounded-t-sm bg-[var(--accent)]"
              style={{ height: record.registeredBytes ? `max(1px, ${94 * record.registeredBytes / peak}%)` : 0 }} />
            <span className="w-1/3 max-w-4 rounded-t-sm bg-[var(--text-muted)]"
              style={{ height: record.logicalBytes ? `max(1px, ${94 * record.logicalBytes / peak}%)` : 0 }} />
          </> : <span className="mb-1 h-px w-1/2 bg-[var(--border-strong)]" />}
        </div>)}
      </div>
      <div className={'flex justify-between ' + note}><span>{points[0]?.day}</span><span>{points.at(-1)?.day}</span></div>
    </div>}
    <dl className="grid grid-cols-3 divide-x divide-[var(--border-subtle)] rounded-md border border-[var(--border-subtle)] bg-[var(--bg-subtle)]">
      {([
        ['capacity.removed', totals.removed, t('capacity.files', { count: totals.removedFiles })],
        ['capacity.restored', totals.restored, t('capacity.files', { count: totals.restoredFiles })],
        ['capacity.collected', totals.collected, t('capacity.objects', { count: totals.collectedBlobs })],
      ] as const).map(([key, value, count]) => <div key={key} className="px-2 py-2 sm:px-3">
        <dt className="text-xs text-[var(--text-secondary)]">{t(key)}</dt>
        <dd className="my-1 text-base font-medium tabular-nums">{formatBytes(value)}</dd>
        <dd className={note}>{count}</dd>
      </div>)}
    </dl>
    <p className="text-xs leading-5 text-[var(--text-secondary)]">{t('capacity.receiptHint')}</p>
    <div className="max-h-44 overflow-auto rounded-md border border-[var(--border-subtle)]">
      <table className="w-full text-xs tabular-nums" aria-label={t('capacity.dailyTable')}>
        <thead className="sticky top-0 bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
          <tr>{(['capacity.date', 'pools.usagePhysical', 'pools.usageColLogical', 'capacity.removed', 'capacity.restored', 'capacity.collected'] as const)
            .map((key) => <th key={key} className={cell + ' font-medium'}>{t(key)}</th>)}</tr>
        </thead>
        <tbody className="divide-y divide-[var(--border-subtle)]">
          {[...records].reverse().map((r) => <tr key={r.day} className="lin-row" onMouseEnter={() => setHighlight(r.day)} onMouseLeave={() => setHighlight('')}>
            <td className={cell}>{r.day}</td>
            <td className={cell}>{r.sampledAt ? formatBytes(r.registeredBytes) : '—'}</td>
            <td className={cell}>{r.sampledAt ? formatBytes(r.logicalBytes) : '—'}</td>
            <td className={cell}>{formatBytes(r.removedBytes)}</td>
            <td className={cell}>{formatBytes(r.restoredBytes)}</td>
            <td className={cell}>{formatBytes(r.collectedBytes)}</td>
          </tr>)}
        </tbody>
      </table>
    </div>
  </div>;
}
