import { useState } from 'react';
import * as Tabs from '@radix-ui/react-tabs';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowUpRight, RefreshCw, Search } from 'lucide-react';
import { getStoragePoolUsage } from '../client/sdk.gen';
import type { StoragePool, StoragePoolUsage } from '../client/types.gen';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { AppSubTabTrigger } from './ui/AppTabs';
import { Button } from './ui/Button';
import { EmptyState } from './ui/EmptyState';
import { ErrorState } from './ui/ErrorState';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';
import { TableSkeleton } from './ui/TableSkeleton';
import { PoolUsageTrend } from './PoolUsageTrend';

const note = 'text-xs leading-5 text-[var(--text-secondary)]';

function Breakdown({ usage }: { usage: StoragePoolUsage }) {
  const { t } = useI18n();
  const segments = [
    { key: 'active', size: usage.activeBytes, count: usage.activeBlobs, color: 'var(--accent)' },
    { key: 'held', size: usage.heldBytes, count: usage.heldBlobs, color: 'var(--text-muted)' },
    { key: 'orphan', size: usage.reclaimableBytes, count: usage.reclaimableBlobCount, color: 'var(--status-warning-base)' },
  ] as const;
  return <div className="space-y-4">
    <div className="flex h-2.5 gap-px overflow-hidden rounded-sm bg-[var(--bg-subtle)]" aria-hidden>
      {segments.filter((s) => s.size > 0).map((s) => <span key={s.key} style={{ flex: s.size, background: s.color }} />)}
    </div>
    <dl className="divide-y divide-[var(--border-subtle)]">
      {segments.map((s) => <div key={s.key} className="flex items-center justify-between gap-4 py-3 text-xs">
        <dt className="min-w-0">
          <div className="flex items-center gap-2 font-medium">
            <span className="size-2 rounded-sm" style={{ background: s.color }} />{t(`capacity.${s.key}`)}
          </div>
          <p className={note + ' pl-4 pt-1'}>{t(`capacity.${s.key}Hint`)}</p>
        </dt>
        <dd className="shrink-0 text-right tabular-nums">
          <strong className="text-sm font-medium">{formatBytes(s.size)}</strong>
          <p className={note}>{t('capacity.objects', { count: s.count.toLocaleString() })}</p>
        </dd>
      </div>)}
    </dl>
    <div className="rounded-md border border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-3 py-2 text-xs">
      <div className="flex flex-wrap justify-between gap-2 font-medium">
        <span>{t('capacity.pending')}</span>
        <span className="tabular-nums">{formatBytes(usage.pendingBytes)} · {t('capacity.objects', { count: usage.pendingBlobs })}</span>
      </div>
      <p className={note + ' mt-1'}>{t('capacity.pendingHint', { count: usage.retryBlobs })}</p>
    </div>
  </div>;
}

function RepoUsage({ usage, close }: { usage: StoragePoolUsage; close: () => void }) {
  const { t } = useI18n();
  const [filter, setFilter] = useState('');
  const rows = (usage.items ?? []).filter((r) => r.name.toLowerCase().includes(filter.trim().toLowerCase()))
    .sort((a, b) => b.usedBytes - a.usedBytes || a.name.localeCompare(b.name));
  const peak = rows[0]?.usedBytes || 1;
  return <div className="space-y-3">
    <TextInput inputLabel={t('capacity.search')} placeholder={t('capacity.search')} value={filter} onChange={setFilter}
      leftIcon={<Search className="size-3.5" />} clearable />
    {!rows.length ? <EmptyState compact title={t(filter ? 'library.noMatches' : 'pools.usageEmpty')} /> :
      <div className="max-h-80 overflow-auto rounded-md border border-[var(--border-subtle)]">
        <table className="w-full text-left text-xs tabular-nums">
          <thead className="sticky top-0 bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
            <tr>{(['pools.usageColRepo', 'pools.usageColAssets', 'pools.usageColLogical', 'pools.usageColQuota', 'pools.usageColQuotaPct'] as const).map((key) =>
              <th key={key} className="whitespace-nowrap px-3 py-2 text-right font-medium first:text-left">{t(key)}</th>)}</tr>
          </thead>
          <tbody className="divide-y divide-[var(--border-subtle)]">{rows.map((r) => {
            const pct = r.quotaUsagePercent;
            const warning = pct !== undefined && pct >= (r.quotaWarnPercent || 80);
            return <tr key={r.id} className="lin-row">
              <td className="min-w-32 max-w-60 px-3 py-2">
                <Link className="inline-flex items-center gap-1 break-all text-[var(--accent-text)] hover:underline"
                  onClick={close} to={`/repositories/${r.id}`}>{r.name}<ArrowUpRight className="size-3 shrink-0" /></Link>
              </td>
              <td className="px-3 py-2 text-right">{r.assetCount.toLocaleString()}</td>
              <td className="min-w-24 whitespace-nowrap px-3 py-2 text-right">
                {formatBytes(r.usedBytes)}
                <div className="mt-1 h-1 overflow-hidden rounded bg-[var(--bg-active)]">
                  <div className="h-full bg-[var(--accent)]" style={{ width: `${100 * r.usedBytes / peak}%` }} />
                </div>
              </td>
              <td className="whitespace-nowrap px-3 py-2 text-right">{r.quotaBytes ? formatBytes(r.quotaBytes) : t('pools.usageUnlimited')}</td>
              <td className="whitespace-nowrap px-3 py-2 text-right" style={{ color: pct !== undefined && pct > 100
                ? 'var(--status-danger-text)' : warning ? 'var(--status-warning-text)' : 'var(--text-secondary)' }}>
                {pct !== undefined ? `${pct.toFixed(1)}%` : '—'}
                {warning && <p className="text-[11px]">{t(pct > 100 ? 'pools.usageOverQuota' : 'overview.alertQuotaWarning')}</p>}
              </td>
            </tr>;
          })}</tbody>
        </table>
      </div>}
    <p className={note}>{t('capacity.repoHint')}</p>
  </div>;
}

export function StoragePoolUsageModal({ pool, onClose }: { pool: StoragePool | null; onClose: () => void }) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: ['storage-pools', pool?.id, 'usage'],
    enabled: Boolean(pool?.id),
    queryFn: async () => unwrap(await getStoragePoolUsage({ path: { id: pool!.id } })),
  });
  const usage = query.data;
  const refresh = () => {
    void query.refetch();
    void qc.invalidateQueries({ queryKey: ['storage-pools'], exact: true });
  };
  return <Modal open={Boolean(pool)} onOpenChange={(open) => { if (!open) onClose(); }}
    title={pool ? t('pools.usageTitle', { name: pool.name }) : ''} description={t('pools.usageSubtitle')} size="2xl">
    {query.isError ? <ErrorState error={query.error} onRetry={refresh} /> : !usage ? (
      <table className="w-full"><tbody><TableSkeleton rows={4} columns={3} /></tbody></table>
    ) : !usage.history ? <p className={note}>{t('capacity.upgrade')}</p> : <>
      <div className="mb-5 grid grid-cols-3 divide-x divide-[var(--border-subtle)] border-y border-[var(--border-subtle)]">
        {[
          [t('pools.usagePhysical'), formatBytes(usage.physicalBytes)],
          [t('pools.usageColLogical'), formatBytes(usage.logicalBytes)],
          [t('capacity.saved'), formatBytes(Math.max(0, usage.logicalBytes - usage.activeBytes))],
        ].map(([label, value]) => <div key={label} className="px-2 py-3 first:pl-0 sm:px-5">
          <p className={note}>{label}</p><p className="mt-1 text-base font-semibold tabular-nums sm:text-xl">{value}</p>
        </div>)}
      </div>
      <Tabs.Root key={usage.poolId} defaultValue="breakdown">
        <Tabs.List className="mb-3 flex flex-wrap gap-1 border-b border-[var(--border-subtle)] pb-2">
          <AppSubTabTrigger value="breakdown">{t('capacity.breakdown')}</AppSubTabTrigger>
          <AppSubTabTrigger value="trend">{t('capacity.trend')}</AppSubTabTrigger>
          <AppSubTabTrigger value="repos">{t('capacity.repos', { count: usage.total })}</AppSubTabTrigger>
        </Tabs.List>
        <Tabs.Content value="breakdown"><Breakdown usage={usage} /></Tabs.Content>
        <Tabs.Content value="trend"><PoolUsageTrend usage={usage} /></Tabs.Content>
        <Tabs.Content value="repos"><RepoUsage usage={usage} close={onClose} /></Tabs.Content>
      </Tabs.Root>
      <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] pt-3">
        <span className="text-[11px] text-[var(--text-muted)]">{t('capacity.measured', { time: formatDate(usage.measuredAt) })}</span>
        <div className="flex gap-2">
          <Button size="sm" variant="ghost" onClick={refresh} disabled={query.isFetching}>
            <RefreshCw className={`size-3.5 ${query.isFetching ? 'motion-safe:animate-spin' : ''}`} />{t('common.refresh')}
          </Button>
          <Button size="sm" variant="secondary" onClick={onClose}>{t('common.close')}</Button>
        </div>
      </div>
    </>}
  </Modal>;
}
