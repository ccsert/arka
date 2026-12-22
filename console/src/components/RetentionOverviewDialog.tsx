import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { getRetentionOverview } from '../client/sdk.gen';
import type { RetentionTotals } from '../client/types.gen';
import { formatBytes, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';

const limit = 10;
const muted = 'text-xs text-[var(--text-muted)]';
const net = (v: RetentionTotals) => formatBytes(v.removedBytes - v.restoredBytes);

export function RetentionOverviewDialog({ close }: { close: () => void }) {
  const { t } = useI18n();
  const [days, setDays] = useState(7);
  const [offset, go] = useState(0);
  const query = useQuery({
    queryKey: ['retention-overview', days, offset], staleTime: 0,
    queryFn: async ({ signal }) => unwrap(await getRetentionOverview({ query: { days, limit, offset }, signal })),
  });
  const data = query.data;
  const totals = data?.totals;
  return <Modal open title={t('cleanupOverview.title')} description={t('cleanupOverview.hint')} size="2xl"
    onOpenChange={(open) => { if (!open) close(); }}>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <div className="w-40">
        <AppSelect ariaLabel={t('cleanupOverview.range')} value={String(days)} onValueChange={(v) => { go(0); setDays(Number(v)); }}
          options={[1, 7, 30].map((n) => ({ label: t('cleanupOverview.days', { days: n }), value: String(n) }))} />
      </div>
      {data && <p className={muted}>{t('cleanupOverview.count', { count: data.total })}</p>}
    </div>
    {query.isError ? <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />
      : !data || !totals ? <p className="py-4 text-xs">{t('common.loading')}</p>
      : !data.total ? <p className="py-8 text-center text-sm">{t('daily.empty')}</p> : <>
        <div className="my-4 grid grid-cols-2 gap-3 sm:grid-cols-4">
          {([
            ['cleanupOverview.net', net(totals)],
            ['cleanupOverview.removed', formatBytes(totals.removedBytes)],
            ['cleanupOverview.restored', formatBytes(totals.restoredBytes)],
            ['cleanupOverview.runs', `${totals.completed} / ${totals.blocked}`],
          ] as const).map(([label, value]) => <div key={label}>
            <div className={muted}>{t(label)}</div>
            <div className="mt-1 text-lg font-semibold tabular-nums">{value}</div>
          </div>)}
        </div>
        <div className="max-h-[48vh] divide-y divide-[var(--border-subtle)] overflow-y-auto border-y border-[var(--border-subtle)]">
          {data.items?.map(({ repoId, name, totals: v }) => <div key={repoId} className="flex items-center justify-between gap-3 py-3">
            <div className="min-w-0 space-y-1">
              <Link className="break-all text-sm font-medium text-[var(--accent-text)] hover:underline"
                to={`/repositories/${repoId}?tab=retention&history=1`}>{name}</Link>
              <p className={muted}>{t('cleanupOverview.details', {
                files: v.removedFiles, restored: v.restoredFiles, completed: v.completed, blocked: v.blocked,
              })}</p>
            </div>
            <div className="shrink-0 text-right text-xs tabular-nums">
              <div className="font-medium">{net(v)}</div>
              <div className={muted}>{formatBytes(v.removedBytes)} − {formatBytes(v.restoredBytes)}</div>
            </div>
          </div>)}
        </div>
        {(offset > 0 || data.total > limit) && <div className="mt-3 flex items-center justify-end gap-2 text-xs">
          <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go(offset - limit)}>{t('search.prev')}</Button>
          {Math.min(offset + 1, data.total)}–{Math.min(offset + limit, data.total)} / {data.total}
          <Button size="sm" variant="secondary" disabled={offset + limit >= data.total} onClick={() => go(offset + limit)}>{t('search.next')}</Button>
        </div>}
      </>}
  </Modal>;
}
