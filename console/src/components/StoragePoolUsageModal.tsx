import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import {
  AlertTriangle,
  Database,
  HardDrive,
  Info,
  RefreshCw,
  Trash2,
} from 'lucide-react';
import { getStoragePoolUsage } from '../client/sdk.gen';
import type { StoragePool } from '../client/types.gen';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';
import { EmptyState } from './ui/EmptyState';
import { ErrorState } from './ui/ErrorState';
import { Modal } from './ui/Modal';
import { StatusBadge } from './ui/StatusBadge';
import { TableSkeleton } from './ui/TableSkeleton';

export function StoragePoolUsageModal({
  pool,
  onClose,
}: {
  pool: StoragePool | null;
  onClose: () => void;
}) {
  const { t } = useI18n();

  const usageQuery = useQuery({
    queryKey: ['storage-pools', pool?.id, 'usage'],
    enabled: Boolean(pool?.id),
    queryFn: async () => unwrap(await getStoragePoolUsage({ path: { id: pool!.id } })),
  });

  const usage = usageQuery.data;
  const items = usage?.items ?? [];

  return (
    <Modal
      open={Boolean(pool)}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={pool ? t('pools.usageTitle', { name: pool.name }) : ''}
      description={t('pools.usageSubtitle')}
      size="2xl"
    >
      <div className="space-y-4">
        {usageQuery.isError ? (
          <ErrorState error={usageQuery.error} onRetry={() => void usageQuery.refetch()} />
        ) : (
          <>
            {/* Top 3 KPI Cards */}
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
              <div
                className="rounded-lg border px-3.5 py-3"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <div className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  <HardDrive className="h-3.5 w-3.5" style={{ color: 'var(--accent)' }} />
                  <span>{t('pools.usagePhysical')}</span>
                </div>
                <div
                  className="tabular-nums mt-1 text-lg font-semibold tracking-tight"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {usage ? formatBytes(usage.physicalBytes) : '—'}
                </div>
                <div className="tabular-nums mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {usage ? t('pools.usagePhysicalBlobs', { count: usage.blobCount.toLocaleString() }) : '—'}
                </div>
              </div>

              <div
                className="rounded-lg border px-3.5 py-3"
                style={{
                  backgroundColor:
                    usage && usage.reclaimableBytes > 0
                      ? 'var(--status-warning-bg)'
                      : 'var(--bg-subtle)',
                  borderColor:
                    usage && usage.reclaimableBytes > 0
                      ? 'var(--status-warning-border)'
                      : 'var(--border-subtle)',
                }}
              >
                <div
                  className="flex items-center gap-1.5 text-[11px]"
                  style={{
                    color:
                      usage && usage.reclaimableBytes > 0
                        ? 'var(--status-warning-text)'
                        : 'var(--text-muted)',
                  }}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  <span>{t('pools.usageReclaimable')}</span>
                </div>
                <div
                  className="tabular-nums mt-1 text-lg font-semibold tracking-tight"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {usage ? formatBytes(usage.reclaimableBytes) : '—'}
                </div>
                <div className="tabular-nums mt-0.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {usage
                    ? t('pools.usageReclaimableBlobs', {
                        count: usage.reclaimableBlobCount.toLocaleString(),
                      })
                    : '—'}
                </div>
              </div>

              <div
                className="rounded-lg border px-3.5 py-3"
                style={{
                  backgroundColor: 'var(--bg-subtle)',
                  borderColor: 'var(--border-subtle)',
                }}
              >
                <div className="flex items-center justify-between gap-1 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  <span className="flex items-center gap-1.5">
                    <Database className="h-3.5 w-3.5" style={{ color: 'var(--text-muted)' }} />
                    <span>{t('pools.usageRepos')}</span>
                  </span>
                  <button
                    type="button"
                    onClick={() => void usageQuery.refetch()}
                    title={t('common.refresh')}
                    aria-label={t('common.refresh')}
                    className="cursor-pointer rounded p-0.5 transition-colors hover:bg-[var(--bg-hover)]"
                  >
                    <RefreshCw
                      className={`h-3 w-3 ${usageQuery.isFetching ? 'animate-spin' : ''}`}
                    />
                  </button>
                </div>
                <div
                  className="tabular-nums mt-1 text-lg font-semibold tracking-tight"
                  style={{ color: 'var(--text-primary)' }}
                >
                  {usage ? usage.total.toLocaleString() : '—'}
                </div>
                <div className="tabular-nums mt-0.5 truncate text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  {usage ? t('pools.usageMeasuredAt', { time: formatDate(usage.measuredAt) }) : '—'}
                </div>
              </div>
            </div>

            {/* Repository Logical Usage Table */}
            <div
              className="overflow-hidden rounded-lg border"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
            >
              <div className="max-h-72 overflow-y-auto">
                <table className="w-full text-left text-xs">
                  <thead
                    className="sticky top-0 border-b text-[11px] font-medium uppercase tracking-wider"
                    style={{
                      backgroundColor: 'var(--bg-subtle)',
                      borderColor: 'var(--border-subtle)',
                      color: 'var(--text-muted)',
                    }}
                  >
                    <tr>
                      <th className="whitespace-nowrap px-4 py-2">{t('pools.usageColRepo')}</th>
                      <th className="whitespace-nowrap px-3 py-2 text-right">
                        {t('pools.usageColAssets')}
                      </th>
                      <th className="whitespace-nowrap px-3 py-2 text-right">
                        {t('pools.usageColLogical')}
                      </th>
                      <th className="whitespace-nowrap px-3 py-2 text-right">
                        {t('pools.usageColQuota')}
                      </th>
                      <th className="whitespace-nowrap px-4 py-2">{t('pools.usageColQuotaPct')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                    {usageQuery.isLoading ? (
                      <TableSkeleton rows={3} columns={5} />
                    ) : items.length === 0 ? (
                      <tr>
                        <td colSpan={5}>
                          <EmptyState
                            compact
                            icon={<Database className="h-4 w-4" />}
                            title={t('pools.usageEmpty')}
                          />
                        </td>
                      </tr>
                    ) : (
                      items.map((item) => {
                        const hasQuota = item.quotaBytes > 0 && item.quotaUsagePercent !== undefined;
                        const pct = item.quotaUsagePercent ?? 0;
                        const overQuota = hasQuota && pct > 100;
                        const warnQuota = hasQuota && !overQuota && pct >= 80;
                        return (
                          <tr
                            key={item.id}
                            className="lin-row"
                            style={{ borderColor: 'var(--border-subtle)' }}
                          >
                            <td className="px-4 py-2.5">
                              <Link
                                to={`/repositories/${item.id}`}
                                onClick={onClose}
                                className="font-medium hover:underline"
                                style={{ color: 'var(--accent-text)' }}
                              >
                                {item.name}
                              </Link>
                            </td>
                            <td
                              className="tabular-nums whitespace-nowrap px-3 py-2.5 text-right"
                              style={{ color: 'var(--text-secondary)' }}
                            >
                              {item.assetCount.toLocaleString()}
                            </td>
                            <td
                              className="tabular-nums whitespace-nowrap px-3 py-2.5 text-right font-medium"
                              style={{ color: 'var(--text-primary)' }}
                            >
                              {formatBytes(item.usedBytes)}
                            </td>
                            <td
                              className="tabular-nums whitespace-nowrap px-3 py-2.5 text-right"
                              style={{ color: 'var(--text-muted)' }}
                            >
                              {item.quotaBytes > 0
                                ? formatBytes(item.quotaBytes)
                                : t('pools.usageUnlimited')}
                            </td>
                            <td className="whitespace-nowrap px-4 py-2.5">
                              {hasQuota ? (
                                <div className="flex items-center gap-2">
                                  <div
                                    className="h-1.5 w-20 overflow-hidden rounded-full"
                                    style={{ backgroundColor: 'var(--bg-active)' }}
                                  >
                                    <div
                                      className="h-full rounded-full"
                                      style={{
                                        width: `${Math.min(100, Math.max(0, pct))}%`,
                                        backgroundColor: overQuota
                                          ? 'var(--status-danger-base)'
                                          : warnQuota
                                            ? 'var(--status-warning-base)'
                                            : 'var(--accent)',
                                      }}
                                    />
                                  </div>
                                  <span
                                    className="tabular-nums font-mono text-[11px] font-medium"
                                    style={{
                                      color: overQuota
                                        ? 'var(--status-danger-text)'
                                        : warnQuota
                                          ? 'var(--status-warning-text)'
                                          : 'var(--text-secondary)',
                                    }}
                                  >
                                    {Math.round(pct)}%
                                  </span>
                                  {overQuota && (
                                    <StatusBadge tone="danger" dot={false}>
                                      <span className="inline-flex items-center gap-1 whitespace-nowrap">
                                        <AlertTriangle className="h-2.5 w-2.5 shrink-0" />
                                        <span>{t('pools.usageOverQuota')}</span>
                                      </span>
                                    </StatusBadge>
                                  )}
                                </div>
                              ) : (
                                <span style={{ color: 'var(--text-muted)' }}>—</span>
                              )}
                            </td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>
            </div>

            {/* Logical vs Physical Footnote */}
            <div
              className="flex items-start gap-2 rounded-md border px-3 py-2 text-[11px] leading-relaxed"
              style={{
                backgroundColor: 'var(--bg-subtle)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-muted)',
              }}
            >
              <Info className="mt-0.5 h-3.5 w-3.5 shrink-0" />
              <span>{t('pools.usageFootnote')}</span>
            </div>
          </>
        )}

        <div className="flex justify-end pt-1">
          <Button type="button" variant="secondary" onClick={onClose}>
            {t('common.close')}
          </Button>
        </div>
      </div>
    </Modal>
  );
}
