import { useQuery } from '@tanstack/react-query';
import {
  AlertTriangle,
  Cpu,
  Database,
  HardDrive,
  Layers,
  RefreshCw,
  ShieldCheck,
  WifiOff,
} from 'lucide-react';
import { getScannerStatus } from '../client/sdk.gen';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import {
  canViewScannerStatus,
  computeScannerDiskAllocatedBytes,
  computeUtilizationPct,
  resolveScannerStatusState,
  type ScannerStatusState,
} from '../lib/m4Payloads';
import { Button } from './ui/Button';
import { StatusBadge, type StatusTone } from './ui/StatusBadge';

function stateBadgeTone(state: ScannerStatusState): StatusTone {
  switch (state) {
    case 'ready':
      return 'success';
    case 'db_not_ready':
      return 'warning';
    case 'disconnected':
      return 'danger';
    case 'unconfigured':
    default:
      return 'neutral';
  }
}

function meterColor(pct: number, alert = false): string {
  if (alert || pct >= 90) return 'var(--status-danger-base)';
  if (pct >= 75) return 'var(--status-warning-base)';
  return 'var(--accent)';
}

export function ScannerStatusCard() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const isAdmin = canViewScannerStatus(principal);

  const scannerQuery = useQuery({
    queryKey: ['platform', 'security', 'scanner-status'],
    enabled: isAdmin,
    refetchInterval: 10000,
    queryFn: async () => unwrap(await getScannerStatus()),
  });

  if (!isAdmin) {
    return null;
  }

  const data = scannerQuery.data;
  const state = resolveScannerStatusState(data);

  const stateLabel =
    state === 'ready'
      ? t('scanner.stateReady')
      : state === 'db_not_ready'
        ? t('scanner.stateDbNotReady')
        : state === 'disconnected'
          ? t('scanner.stateDisconnected')
          : t('scanner.stateUnconfigured');

  const concPct = data ? computeUtilizationPct(data.active, data.maxConcurrent) : 0;
  const queuePct = data ? computeUtilizationPct(data.queueDepth, data.maxQueueDepth) : 0;
  const diskAllocated = data ? computeScannerDiskAllocatedBytes(data) : 0;
  const diskPct = data ? computeUtilizationPct(diskAllocated, data.diskQuotaBytes) : 0;

  return (
    <section
      className="px-6 py-5"
      style={{ borderColor: 'var(--border-subtle)' }}
      data-testid="scanner-sidecar-card"
    >
      <div className="mb-3 flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <ShieldCheck className="h-4 w-4 shrink-0" style={{ color: 'var(--accent)' }} />
            <h2 className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              {t('scanner.title')}
            </h2>
            {data && (
              <StatusBadge tone={stateBadgeTone(state)} pulse={state === 'ready'}>
                {stateLabel}
              </StatusBadge>
            )}
            {data?.connected && (
              <StatusBadge tone={data.dbAutoUpdate ? 'info' : 'neutral'} dot={false}>
                {data.dbAutoUpdate ? t('scanner.autoUpdateDb') : t('scanner.offlineStaticDb')}
              </StatusBadge>
            )}
          </div>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('scanner.subtitle')}
          </p>
        </div>

        <Button
          size="sm"
          variant="ghost"
          aria-label={t('common.refresh')}
          title={t('common.refresh')}
          onClick={() => void scannerQuery.refetch()}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${scannerQuery.isFetching ? 'motion-safe:animate-spin' : ''}`} />
        </Button>
      </div>

      {scannerQuery.isLoading ? (
        <div className="py-4 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('common.loading')}
        </div>
      ) : scannerQuery.isError ? (
        <div
          className="rounded-md border px-3.5 py-2.5 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          {scannerQuery.error.message}
        </div>
      ) : !data || state === 'unconfigured' ? (
        <div
          className="rounded-md border px-3.5 py-3 text-xs leading-relaxed"
          style={{
            borderColor: 'var(--border-subtle)',
            backgroundColor: 'var(--bg-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {t('scanner.unconfiguredHint')}
        </div>
      ) : state === 'disconnected' ? (
        <div
          className="flex items-start gap-2.5 rounded-md border px-3.5 py-3 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          <WifiOff className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
          <div className="min-w-0 space-y-0.5">
            <div className="font-semibold">{t('scanner.stateDisconnected')}</div>
            {data.reason && (
              <div className="font-mono text-[11px] opacity-90">
                {t('scanner.disconnectedReason')}: {data.reason}
              </div>
            )}
          </div>
        </div>
      ) : (
        <div className="space-y-3">
          {state === 'db_not_ready' && (
            <div
              className="flex items-start gap-2.5 rounded-md border px-3.5 py-2.5 text-xs"
              style={{
                backgroundColor: 'var(--status-warning-bg)',
                borderColor: 'var(--status-warning-border)',
                color: 'var(--status-warning-text)',
              }}
            >
              <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
              <div className="min-w-0">
                <div>{t('scanner.dbNotReadyHint')}</div>
                {data.reason && (
                  <div className="mt-0.5 font-mono text-[11px] opacity-90">{data.reason}</div>
                )}
              </div>
            </div>
          )}

          {/* Engine & Offline DB Metadata Row */}
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            <div
              className="rounded-md border px-3.5 py-2.5 text-xs"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <div className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                <Cpu className="h-3.5 w-3.5" />
                <span>{t('scanner.enginesLabel')}</span>
              </div>
              <div className="mt-1.5 flex flex-wrap items-center gap-2 font-mono text-xs">
                <span
                  className="rounded border px-2 py-0.5 font-medium"
                  style={{
                    borderColor: 'var(--border-subtle)',
                    backgroundColor: 'var(--bg-surface)',
                    color: 'var(--text-primary)',
                  }}
                >
                  Syft {data.syftVersion || '—'}
                </span>
                <span
                  className="rounded border px-2 py-0.5 font-medium"
                  style={{
                    borderColor: 'var(--border-subtle)',
                    backgroundColor: 'var(--bg-surface)',
                    color: 'var(--text-primary)',
                  }}
                >
                  Grype {data.grypeVersion || '—'}
                </span>
              </div>
            </div>

            <div
              className="rounded-md border px-3.5 py-2.5 text-xs"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                  <Database className="h-3.5 w-3.5" />
                  <span>{t('scanner.dbVersionLabel')}</span>
                </span>
                <StatusBadge tone={data.dbReady ? 'success' : 'warning'} dot={false} className="text-[10px]">
                  {data.dbSchema
                    ? `${t('scanner.dbSchema')} v${data.dbSchema.replace(/^v/i, '')}`
                    : data.dbReady
                      ? t('common.healthy')
                      : t('scanner.stateDbNotReady')}
                </StatusBadge>
              </div>
              <div className="mt-1.5 flex flex-wrap items-baseline justify-between gap-2">
                <span
                  className="font-mono font-semibold tabular-nums"
                  style={{ color: 'var(--text-primary)' }}
                  title={data.dbVersion || undefined}
                >
                  {data.dbVersion
                    ? /^\d{4}-\d{2}-\d{2}T/.test(data.dbVersion)
                      ? formatDate(data.dbVersion)
                      : data.dbVersion
                    : '—'}
                </span>
                {data.dbBuiltAt && (
                  <span className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                    {t('scanner.dbBuiltAt')}: {formatDate(data.dbBuiltAt)}
                  </span>
                )}
              </div>
            </div>
          </div>

          {/* Backpressure & Capacity Meters */}
          <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
            {/* Concurrency */}
            <CapacityMeterCard
              icon={<Layers className="h-3.5 w-3.5" />}
              label={t('scanner.concurrencyLabel')}
              headline={`${data.active} / ${data.maxConcurrent}`}
              pct={concPct}
              barColor={meterColor(concPct)}
              sub={t('scanner.concurrencySub', {
                active: data.active,
                max: data.maxConcurrent,
              })}
            />

            {/* Queue Depth */}
            <CapacityMeterCard
              icon={<RefreshCw className="h-3.5 w-3.5" />}
              label={t('scanner.queueLabel')}
              headline={`${data.queueDepth} / ${data.maxQueueDepth}`}
              pct={queuePct}
              barColor={meterColor(queuePct, data.queueRejectedTotal > 0 && queuePct >= 80)}
              sub={t('scanner.queueSub', {
                depth: data.queueDepth,
                max: data.maxQueueDepth,
                rejected: data.queueRejectedTotal,
              })}
              badge={
                data.queueRejectedTotal > 0 ? (
                  <StatusBadge tone="warning" dot={false} className="tabular-nums text-[10px]">
                    429 × {data.queueRejectedTotal}
                  </StatusBadge>
                ) : undefined
              }
            />

            {/* Temp Disk Quota */}
            <CapacityMeterCard
              icon={<HardDrive className="h-3.5 w-3.5" />}
              label={t('scanner.diskLabel')}
              headline={`${formatBytes(diskAllocated)} / ${formatBytes(data.diskQuotaBytes)}`}
              pct={diskPct}
              barColor={meterColor(diskPct, !data.diskReady)}
              sub={t('scanner.diskSub', {
                used: formatBytes(diskAllocated),
                quota: formatBytes(data.diskQuotaBytes),
                avail: formatBytes(data.diskAvailableBytes),
              })}
              extraSub={
                data.diskRejectedTotal > 0
                  ? t('scanner.diskRejected', { count: data.diskRejectedTotal })
                  : undefined
              }
              badge={
                <StatusBadge
                  tone={data.diskReady ? 'success' : 'danger'}
                  dot={false}
                  className="text-[10px]"
                >
                  {data.diskReady ? t('scanner.diskReady') : t('scanner.diskNotReady')}
                </StatusBadge>
              }
            />
          </div>
        </div>
      )}
    </section>
  );
}

function CapacityMeterCard({
  icon,
  label,
  headline,
  pct,
  barColor,
  sub,
  extraSub,
  badge,
}: {
  icon: React.ReactNode;
  label: string;
  headline: string;
  pct: number;
  barColor: string;
  sub: string;
  extraSub?: string;
  badge?: React.ReactNode;
}) {
  return (
    <div
      className="rounded-md border px-3.5 py-2.5"
      style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {icon}
          <span>{label}</span>
        </span>
        {badge}
      </div>
      <div className="mt-1.5 flex items-baseline justify-between gap-2">
        <span
          className="tabular-nums font-mono text-sm font-semibold tracking-tight"
          style={{ color: 'var(--text-primary)' }}
        >
          {headline}
        </span>
        <span className="tabular-nums font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
          {pct}%
        </span>
      </div>
      <div
        className="mt-2 h-1.5 w-full overflow-hidden rounded-full"
        style={{ backgroundColor: 'var(--bg-active)' }}
      >
        <div
          className="h-full rounded-full transition-all"
          style={{ width: `${pct}%`, backgroundColor: barColor }}
        />
      </div>
      <div className="tabular-nums mt-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
        {sub}
      </div>
      {extraSub && (
        <div className="tabular-nums mt-0.5 text-[10px] font-medium" style={{ color: 'var(--status-danger-text)' }}>
          {extraSub}
        </div>
      )}
    </div>
  );
}
