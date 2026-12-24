import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  AlertCircle,
  AlertTriangle,
  ArrowRight,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Info,
  Loader2,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Terminal,
} from 'lucide-react';
import {
  getMigrationCutoverReadiness,
  getMigrationReconciliation,
  retryFailedMigrationItems,
  syncMigrationCutover,
} from '../client/sdk.gen';
import type {
  MigrationCutoverBlocker,
  MigrationEntityCount,
  MigrationJob,
  MigrationRepositoryReadiness,
} from '../client/types.gen';
import { Button } from './ui/Button';
import { CopyButton } from './ui/CopyButton';
import { StatusBadge, type StatusTone } from './ui/StatusBadge';
import { useToast } from './ui/Toast';
import { ApiError, formatBytes, formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import {
  buildCutoverCheckCliCommand,
  buildRetryAllFailedAssetsBody,
  buildRetrySelectedFailedBody,
  buildSyncCutoverBody,
  canRetrySelectedFailedItems,
  MIGRATION_KINDS,
  RECONCILIATION_STATUSES,
  type MigrationKind,
  type ReconciliationStatus,
} from '../lib/m3Payloads';

const RECONCILE_PAGE_SIZE = 50;

export type WorkbenchView = 'readiness' | 'reconciliation';

export interface MigrationCutoverWorkbenchProps {
  job: MigrationJob;
  targetRepoName?: string;
  polling: boolean;
  initialView?: WorkbenchView;
  initialSourceWide?: boolean;
  onViewChange?: (view: WorkbenchView) => void;
  onSourceWideChange?: (sourceWide: boolean) => void;
  onJobAccepted: (job: MigrationJob) => void;
}

function readinessTone(status: MigrationRepositoryReadiness['status']): StatusTone {
  switch (status) {
    case 'verified':
      return 'success';
    case 'manual_required':
      return 'warning';
    case 'blocked':
    default:
      return 'danger';
  }
}

function blockerTone(status: MigrationCutoverBlocker['status']): StatusTone {
  switch (status) {
    case 'manual_required':
      return 'warning';
    case 'blocked':
    case 'failed':
    default:
      return 'danger';
  }
}

function reconciliationTone(status: ReconciliationStatus): StatusTone {
  switch (status) {
    case 'succeeded':
      return 'success';
    case 'failed':
    case 'blocked':
      return 'danger';
    case 'manual_required':
      return 'warning';
    case 'skipped':
    default:
      return 'neutral';
  }
}

function sumCountsByKey(
  counts: readonly MigrationEntityCount[],
  field: 'kind' | 'status',
): Map<string, number> {
  const map = new Map<string, number>();
  for (const row of counts) {
    const k = row[field];
    map.set(k, (map.get(k) ?? 0) + row.total);
  }
  return map;
}

export function MigrationCutoverWorkbench({
  job,
  targetRepoName,
  polling,
  initialView = 'readiness',
  initialSourceWide = false,
  onViewChange,
  onSourceWideChange,
  onJobAccepted,
}: MigrationCutoverWorkbenchProps) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [view, setView] = useState<WorkbenchView>(initialView);
  const [sourceWide, setSourceWide] = useState<boolean>(initialSourceWide);
  const [kindFilter, setKindFilter] = useState<MigrationKind | ''>('');
  const [statusFilter, setStatusFilter] = useState<ReconciliationStatus | ''>('');
  const [offset, setOffset] = useState(0);
  const [selectedFailedIds, setSelectedFailedIds] = useState<string[]>([]);
  const [expandedRepos, setExpandedRepos] = useState<Record<string, boolean>>({});

  useEffect(() => {
    setView(initialView);
  }, [initialView]);

  useEffect(() => {
    setSourceWide(initialSourceWide);
  }, [initialSourceWide]);

  useEffect(() => {
    setKindFilter('');
    setStatusFilter('');
    setOffset(0);
    setSelectedFailedIds([]);
    setExpandedRepos({});
  }, [job.id]);

  const handleViewChange = (next: WorkbenchView) => {
    setView(next);
    onViewChange?.(next);
  };

  const handleSourceWideChange = (next: boolean) => {
    setSourceWide(next);
    onSourceWideChange?.(next);
  };

  // Reconciliation query (also detects whether this job is enrolled in cutover mode — 404 means non-cutover historical job).
  const reconcileQuery = useQuery({
    queryKey: ['migrations', 'reconciliation', job.id, kindFilter, statusFilter, offset],
    enabled: Boolean(job.id),
    retry: false,
    queryFn: async () =>
      unwrap(
        await getMigrationReconciliation({
          path: { id: job.id },
          query: {
            kind: kindFilter || undefined,
            status: statusFilter || undefined,
            limit: RECONCILE_PAGE_SIZE,
            offset,
          },
        }),
      ),
  });

  const isNonCutover404 =
    reconcileQuery.isError &&
    reconcileQuery.error instanceof ApiError &&
    reconcileQuery.error.status === 404;

  const readinessQuery = useQuery({
    queryKey: ['migrations', 'cutover-readiness', job.id, sourceWide],
    enabled: Boolean(job.id) && !isNonCutover404,
    retry: false,
    queryFn: async () =>
      unwrap(
        await getMigrationCutoverReadiness({
          path: { id: job.id },
          query: {
            sourceWide,
            limit: 50,
            offset: 0,
          },
        }),
      ),
  });

  // Auto-expand repositories that have blockers on first load of readiness data.
  useEffect(() => {
    const items = readinessQuery.data?.items ?? [];
    if (items.length === 0) return;
    setExpandedRepos((prev) => {
      const next = { ...prev };
      let changed = false;
      for (const repo of items) {
        const key = `${repo.jobId}:${repo.sourceRepository}`;
        if (next[key] === undefined && (repo.blockers ?? []).length > 0) {
          next[key] = true;
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [readinessQuery.data]);

  const retrySelectedMut = useMutation({
    mutationFn: async (args: { sourceRepository: string; itemIds: string[] }) => {
      const body = buildRetrySelectedFailedBody(args.sourceRepository, args.itemIds);
      if (!body) {
        throw new Error('No failed items selected');
      }
      return unwrap(
        await retryFailedMigrationItems({
          path: { id: job.id },
          body,
        }),
      );
    },
    onSuccess: (nextJob) => {
      setSelectedFailedIds([]);
      toast.success(t('mig.retryStartedToast'));
      onJobAccepted(nextJob);
    },
    onError: (err) => toast.apiError(err),
  });

  const retryAllMut = useMutation({
    mutationFn: async (sourceRepository: string) =>
      unwrap(
        await retryFailedMigrationItems({
          path: { id: job.id },
          body: buildRetryAllFailedAssetsBody(sourceRepository),
        }),
      ),
    onSuccess: (nextJob) => {
      setSelectedFailedIds([]);
      toast.success(t('mig.retryStartedToast'));
      onJobAccepted(nextJob);
    },
    onError: (err) => toast.apiError(err),
  });

  const syncMut = useMutation({
    mutationFn: async (jobWatermark: string | null | undefined) =>
      unwrap(
        await syncMigrationCutover({
          path: { id: job.id },
          body: buildSyncCutoverBody(jobWatermark),
        }),
      ),
    onSuccess: (nextJob) => {
      toast.success(t('mig.syncStartedToast'));
      onJobAccepted(nextJob);
    },
    onError: (err) => toast.apiError(err),
  });

  const isBusy = polling || retrySelectedMut.isPending || retryAllMut.isPending || syncMut.isPending;

  const reconcileData = reconcileQuery.data;
  const readinessData = readinessQuery.data;
  const counts = reconcileData?.counts ?? [];
  const reconcileItems = reconcileData?.items ?? [];
  const readinessItems = readinessData?.items ?? [];

  const kindCountMap = useMemo(() => sumCountsByKey(counts, 'kind'), [counts]);
  const statusCountMap = useMemo(() => sumCountsByKey(counts, 'status'), [counts]);
  const totalCountAll = useMemo(
    () => counts.reduce((acc, row) => acc + row.total, 0),
    [counts],
  );

  // Strictly use the current job's saved watermark (from reconciliation or this job's readiness entry).
  // Never use browser current time or the sourceWide aggregated watermark.
  const currentJobWatermark = useMemo(() => {
    if (reconcileData !== undefined) return reconcileData.watermark;
    const ownEntry = readinessItems.find((item) => item.jobId === job.id);
    return ownEntry ? ownEntry.watermark : null;
  }, [reconcileData, readinessItems, job.id]);

  const selectableFailedOnPage = useMemo(
    () =>
      reconcileItems
        .filter((item) => item.kind === 'asset' && item.status === 'failed')
        .map((item) => item.itemId),
    [reconcileItems],
  );

  const selectedSet = useMemo(() => new Set(selectedFailedIds), [selectedFailedIds]);

  const allFailedOnPageSelected =
    selectableFailedOnPage.length > 0 &&
    selectableFailedOnPage.every((id) => selectedSet.has(id));

  const toggleSelectFailed = (itemId: string) => {
    setSelectedFailedIds((prev) =>
      prev.includes(itemId) ? prev.filter((id) => id !== itemId) : [...prev, itemId],
    );
  };

  const toggleSelectAllFailedOnPage = () => {
    if (allFailedOnPageSelected) {
      const pageSet = new Set(selectableFailedOnPage);
      setSelectedFailedIds((prev) => prev.filter((id) => !pageSet.has(id)));
    } else {
      setSelectedFailedIds((prev) => Array.from(new Set([...prev, ...selectableFailedOnPage])));
    }
  };

  const handleRefreshAll = () => {
    void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] });
    void reconcileQuery.refetch();
    if (!isNonCutover404) {
      void readinessQuery.refetch();
    }
  };

  const cliCommand = buildCutoverCheckCliCommand(job.id, sourceWide);
  const displayTargetRepo =
    reconcileData?.targetRepository || targetRepoName || job.targetRepoId.slice(0, 8);

  const kindLabel = (kind: string): string => {
    switch (kind) {
      case 'asset':
        return t('mig.kind.asset');
      case 'user':
        return t('mig.kind.user');
      case 'role':
        return t('mig.kind.role');
      case 'privilege':
        return t('mig.kind.privilege');
      case 'content_selector':
        return t('mig.kind.content_selector');
      case 'routing_rule':
        return t('mig.kind.routing_rule');
      case 'repository_config':
        return t('mig.kind.repository_config');
      default:
        return kind;
    }
  };

  const recStatusLabel = (status: string): string => {
    switch (status) {
      case 'succeeded':
        return t('mig.recStatus.succeeded');
      case 'failed':
        return t('mig.recStatus.failed');
      case 'manual_required':
        return t('mig.recStatus.manual_required');
      case 'blocked':
        return t('mig.recStatus.blocked');
      case 'skipped':
        return t('mig.recStatus.skipped');
      default:
        return status;
    }
  };

  const readinessStatusLabel = (status: MigrationRepositoryReadiness['status']): string => {
    switch (status) {
      case 'verified':
        return t('mig.readinessVerified');
      case 'manual_required':
        return t('mig.readinessManual');
      case 'blocked':
      default:
        return t('mig.readinessBlocked');
    }
  };

  const sourceRepositoryName = reconcileData?.sourceRepository || job.sourceRepoName;
  const failedTotal = reconcileData?.failedTotal ?? readinessData?.failedTotal ?? 0;

  return (
    <section
      className="border-t"
      style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-app)' }}
      data-testid="migration-cutover-workbench"
    >
      {/* Workbench Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-3.5"
        style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
      >
        <div className="min-w-0 space-y-1">
          <div className="flex flex-wrap items-center gap-2">
            <ShieldCheck className="h-4 w-4 shrink-0" style={{ color: 'var(--accent)' }} />
            <h2 className="text-[14px] font-semibold tracking-[-0.01em]" style={{ color: 'var(--text-primary)' }}>
              {t('mig.workbenchTitle')}
            </h2>
            <span
              className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[11px]"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-subtle)',
                color: 'var(--text-primary)',
              }}
            >
              <span>{sourceRepositoryName}</span>
              <ArrowRight className="h-3 w-3 opacity-60" />
              <span>{displayTargetRepo}</span>
            </span>
            <span className="inline-flex items-center gap-1 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
              <span>{job.id.length <= 16 ? job.id : job.id.slice(0, 8)}</span>
              <CopyButton value={job.id} />
            </span>
            {polling && (
              <StatusBadge tone="info" pulse>
                <Loader2 className="h-3 w-3 motion-safe:animate-spin" />
                {t('mig.pollingBadge', { status: job.status })}
              </StatusBadge>
            )}
          </div>

          {!isNonCutover404 && (
            <div className="flex flex-wrap items-center gap-3 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              <span className="tabular-nums">
                {t('mig.jobWatermarkBadge')}:{' '}
                <strong className="font-mono font-medium" style={{ color: 'var(--text-secondary)' }}>
                  {currentJobWatermark ? formatDate(currentJobWatermark) : t('mig.watermarkEmpty')}
                </strong>
              </span>
            </div>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {!isNonCutover404 && (
            <Button
              size="sm"
              variant="secondary"
              disabled={isBusy || reconcileQuery.isLoading}
              title={
                currentJobWatermark
                  ? t('mig.syncHintWatermark', { watermark: formatDate(currentJobWatermark) })
                  : t('mig.syncHintFull')
              }
              onClick={() => syncMut.mutate(currentJobWatermark)}
            >
              <RefreshCw className={`h-3.5 w-3.5 ${syncMut.isPending ? 'motion-safe:animate-spin' : ''}`} />
              {syncMut.isPending ? t('mig.syncing') : t('mig.syncBtn')}
            </Button>
          )}
          <Button
            size="sm"
            variant="secondary"
            aria-label={t('common.refresh')}
            title={t('common.refresh')}
            onClick={handleRefreshAll}
          >
            <RefreshCw
              className={`h-3.5 w-3.5 ${
                reconcileQuery.isFetching || readinessQuery.isFetching ? 'motion-safe:animate-spin' : ''
              }`}
            />
          </Button>
        </div>
      </div>

      {/* Job-level lastError callout */}
      {job.lastError && (
        <div
          role="alert"
          className="flex items-start gap-2 border-b px-6 py-2.5 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <div className="min-w-0">
            <span className="font-semibold">{t('mig.lastErrorLabel')}: </span>
            <span className="break-words">{job.lastError}</span>
          </div>
        </div>
      )}

      {/* Gentle Non-Cutover 404 Card with useful Job Execution Summary */}
      {isNonCutover404 ? (
        <div className="space-y-4 p-6">
          <div
            className="grid max-w-4xl grid-cols-2 divide-y rounded-lg border sm:grid-cols-4 sm:divide-x sm:divide-y-0"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <KpiCell label={t('mig.status.completed')} value={job.importedCount.toLocaleString()} color="var(--status-success-text)" />
            <KpiCell label={t('mig.colTransferred')} value={formatBytes(job.bytesTransferred)} />
            <KpiCell label={t('mig.colStarted')} value={formatDate(job.startedAt)} compactValue />
            <KpiCell label={t('mig.colStatus')} value={t(`mig.status.${job.status}`)} compactValue />
          </div>
          <div
            className="flex max-w-4xl items-start gap-3 rounded-lg border p-4"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
            }}
          >
            <Info className="mt-0.5 h-4 w-4 shrink-0" style={{ color: 'var(--accent)' }} />
            <div className="space-y-1 text-xs">
              <div className="font-semibold" style={{ color: 'var(--text-primary)' }}>
                {t('mig.nonCutoverTitle')}
              </div>
              <p className="leading-relaxed" style={{ color: 'var(--text-muted)' }}>
                {t('mig.nonCutoverDesc')}
              </p>
            </div>
          </div>
        </div>
      ) : (
        <div className="space-y-4 p-6">
          {/* Sub-view Switcher + Scope Switcher */}
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div
              className="inline-flex rounded-md border p-0.5"
              style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
            >
              <button
                type="button"
                onClick={() => handleViewChange('readiness')}
                className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded px-3 text-xs font-medium transition-colors"
                style={{
                  backgroundColor: view === 'readiness' ? 'var(--bg-active)' : 'transparent',
                  color: view === 'readiness' ? 'var(--text-primary)' : 'var(--text-muted)',
                }}
              >
                <ShieldCheck className="h-3.5 w-3.5" />
                <span>{t('mig.viewReadiness')}</span>
              </button>
              <button
                type="button"
                onClick={() => handleViewChange('reconciliation')}
                className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded px-3 text-xs font-medium transition-colors"
                style={{
                  backgroundColor: view === 'reconciliation' ? 'var(--bg-active)' : 'transparent',
                  color: view === 'reconciliation' ? 'var(--text-primary)' : 'var(--text-muted)',
                }}
              >
                <RotateCcw className="h-3.5 w-3.5" />
                <span>{t('mig.viewReconciliation')}</span>
                {failedTotal > 0 && (
                  <span
                    className="tabular-nums rounded px-1.5 py-0.25 text-[10px] font-semibold"
                    style={{
                      backgroundColor: 'var(--status-danger-bg)',
                      color: 'var(--status-danger-text)',
                    }}
                  >
                    {failedTotal}
                  </span>
                )}
              </button>
            </div>

            {view === 'readiness' && (
              <div
                className="inline-flex rounded-md border p-0.5"
                style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
              >
                <button
                  type="button"
                  onClick={() => handleSourceWideChange(false)}
                  className="inline-flex h-7 cursor-pointer items-center rounded px-2.5 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: !sourceWide ? 'var(--accent-soft)' : 'transparent',
                    color: !sourceWide ? 'var(--accent-text)' : 'var(--text-muted)',
                  }}
                >
                  {t('mig.scopeSingle')}
                </button>
                <button
                  type="button"
                  onClick={() => handleSourceWideChange(true)}
                  className="inline-flex h-7 cursor-pointer items-center rounded px-2.5 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: sourceWide ? 'var(--accent-soft)' : 'transparent',
                    color: sourceWide ? 'var(--accent-text)' : 'var(--text-muted)',
                  }}
                >
                  {t('mig.scopeSourceWide')}
                </button>
              </div>
            )}
          </div>

          {/* VIEW 1: CUTOVER READINESS DASHBOARD */}
          {view === 'readiness' ? (
            readinessQuery.isLoading ? (
              <div className="py-8 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('common.loading')}
              </div>
            ) : readinessQuery.isError ? (
              <div
                role="alert"
                className="rounded-lg border px-4 py-3 text-xs"
                style={{
                  backgroundColor: 'var(--status-danger-bg)',
                  borderColor: 'var(--status-danger-border)',
                  color: 'var(--status-danger-text)',
                }}
              >
                {readinessQuery.error.message}
              </div>
            ) : readinessData ? (
              <div className="space-y-4">
                {/* Compact 6-KPI Hairline Strip */}
                <div
                  className="grid grid-cols-2 divide-y overflow-hidden rounded-lg border sm:grid-cols-3 xl:grid-cols-6 xl:divide-x xl:divide-y-0"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
                >
                  <KpiCell label={t('mig.kpiTotalRepos')} value={String(readinessData.total)} />
                  <KpiCell
                    label={t('mig.kpiVerified')}
                    value={String(readinessData.verified)}
                    color="var(--status-success-text)"
                  />
                  <KpiCell
                    label={t('mig.kpiManualRequired')}
                    value={String(readinessData.manualRequired)}
                    color={readinessData.manualRequired > 0 ? 'var(--status-warning-text)' : undefined}
                  />
                  <KpiCell
                    label={t('mig.kpiBlocked')}
                    value={String(readinessData.blocked)}
                    color={readinessData.blocked > 0 ? 'var(--status-danger-text)' : undefined}
                  />
                  <KpiCell
                    label={t('mig.kpiFailedAssets')}
                    value={String(readinessData.failedTotal)}
                    color={readinessData.failedTotal > 0 ? 'var(--status-danger-text)' : undefined}
                  />
                  <KpiCell
                    label={t('mig.kpiWatermark')}
                    value={readinessData.watermark ? formatDate(readinessData.watermark) : t('mig.watermarkEmpty')}
                    compactValue
                  />
                </div>

                {/* Compact CLI Gate Command Bar */}
                <div
                  className="flex flex-wrap items-center justify-between gap-2 rounded-lg border px-3.5 py-2.5"
                  style={{
                    borderColor: 'var(--border-subtle)',
                    backgroundColor: 'var(--bg-surface)',
                  }}
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                      <Terminal className="h-3.5 w-3.5 shrink-0" />
                      <span>{t('mig.cliGateLabel')}</span>
                    </div>
                    <code
                      className="mt-1 block truncate font-mono text-xs"
                      style={{ color: 'var(--text-primary)' }}
                      title={cliCommand}
                    >
                      {cliCommand}
                    </code>
                  </div>
                  <CopyButton value={cliCommand} label={t('common.copy')} />
                </div>

                {/* Per-Repository Readiness Cards */}
                <div className="space-y-3">
                  {readinessItems.map((repoItem) => {
                    const rowKey = `${repoItem.jobId}:${repoItem.sourceRepository}`;
                    const blockers = repoItem.blockers ?? [];
                    const hasBlockers = blockers.length > 0 || repoItem.blockerTotal > 0;
                    const expanded = Boolean(expandedRepos[rowKey]);
                    const tone = readinessTone(repoItem.status);

                    return (
                      <div
                        key={rowKey}
                        className="overflow-hidden rounded-lg border"
                        style={{
                          borderColor:
                            repoItem.status === 'blocked'
                              ? 'var(--status-danger-border)'
                              : repoItem.status === 'manual_required'
                                ? 'var(--status-warning-border)'
                                : 'var(--border-subtle)',
                          backgroundColor: 'var(--bg-surface)',
                        }}
                      >
                        <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
                          <div className="min-w-0 space-y-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="inline-flex items-center gap-1.5 font-mono text-xs font-semibold" style={{ color: 'var(--text-primary)' }}>
                                <span>{repoItem.sourceRepository}</span>
                                <ArrowRight className="h-3.5 w-3.5 opacity-60" />
                                <span>{repoItem.targetRepository}</span>
                              </span>
                              <StatusBadge tone={tone}>
                                {readinessStatusLabel(repoItem.status)}
                              </StatusBadge>
                              {hasBlockers && (
                                <span
                                  className="tabular-nums rounded px-1.5 py-0.5 text-[11px] font-medium"
                                  style={{
                                    backgroundColor:
                                      repoItem.status === 'blocked'
                                        ? 'var(--status-danger-bg)'
                                        : 'var(--status-warning-bg)',
                                    color:
                                      repoItem.status === 'blocked'
                                        ? 'var(--status-danger-text)'
                                        : 'var(--status-warning-text)',
                                  }}
                                >
                                  {t('mig.blockersCount', { count: repoItem.blockerTotal || blockers.length })}
                                </span>
                              )}
                            </div>

                            <div className="flex flex-wrap items-center gap-4 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              <span className="tabular-nums">
                                {t('mig.verifiedAtLabel')}: {formatDate(repoItem.verifiedAt)}
                              </span>
                              <span className="tabular-nums">
                                {t('mig.watermarkLabel')}: {repoItem.watermark ? formatDate(repoItem.watermark) : t('mig.watermarkEmpty')}
                              </span>
                            </div>
                          </div>

                          <div className="flex shrink-0 items-center gap-2">
                            {hasBlockers ? (
                              <Button
                                size="sm"
                                variant="secondary"
                                onClick={() =>
                                  setExpandedRepos((prev) => ({ ...prev, [rowKey]: !prev[rowKey] }))
                                }
                              >
                                {expanded ? (
                                  <ChevronDown className="h-3.5 w-3.5" />
                                ) : (
                                  <ChevronRight className="h-3.5 w-3.5" />
                                )}
                                {expanded ? t('mig.collapseBlockers') : t('mig.expandBlockers')}
                              </Button>
                            ) : (
                              <span
                                className="inline-flex items-center gap-1.5 text-xs"
                                style={{ color: 'var(--status-success-text)' }}
                              >
                                <CheckCircle2 className="h-3.5 w-3.5" />
                                <span>{t('mig.noBlockers')}</span>
                              </span>
                            )}
                          </div>
                        </div>

                        {hasBlockers && expanded && (
                          <div
                            className="divide-y border-t"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-subtle)',
                            }}
                          >
                            {blockers.map((blocker, idx) => {
                              const bTone = blockerTone(blocker.status);
                              const accentColor =
                                blocker.status === 'manual_required'
                                  ? 'var(--status-warning-base)'
                                  : 'var(--status-danger-base)';
                              return (
                                <div
                                  key={`${blocker.kind}:${blocker.itemId}:${idx}`}
                                  className="space-y-2 px-4 py-3 text-xs"
                                  style={{ borderColor: 'var(--border-subtle)' }}
                                >
                                  <div className="flex flex-wrap items-center gap-2">
                                    <span
                                      className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                                      style={{
                                        borderColor: 'var(--border-subtle)',
                                        backgroundColor: 'var(--bg-surface)',
                                        color: 'var(--text-secondary)',
                                      }}
                                    >
                                      {kindLabel(blocker.kind)}
                                    </span>
                                    <StatusBadge tone={bTone} dot={false}>
                                      {recStatusLabel(blocker.status)}
                                    </StatusBadge>
                                    <code
                                      className="break-all font-mono text-[11px] font-medium"
                                      style={{ color: 'var(--text-primary)' }}
                                    >
                                      {blocker.itemId}
                                    </code>
                                  </div>

                                  {blocker.reason && (
                                    <p className="leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
                                      {blocker.reason}
                                    </p>
                                  )}

                                  {blocker.expression && (
                                    <div className="space-y-1">
                                      <div className="text-[10px] font-medium uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
                                        {t('mig.blockerExpression')}
                                      </div>
                                      <pre
                                        className="overflow-x-auto whitespace-pre-wrap break-all rounded-md border px-3 py-2 font-mono text-[11px]"
                                        style={{
                                          backgroundColor: 'var(--bg-code)',
                                          borderColor: 'var(--border-subtle)',
                                          color: 'var(--text-code)',
                                        }}
                                      >
                                        {blocker.expression}
                                      </pre>
                                    </div>
                                  )}

                                  {blocker.suggestedAction && (
                                    <div
                                      className="flex items-start gap-2 rounded-md border px-3 py-2 text-[11px]"
                                      style={{
                                        backgroundColor: 'var(--bg-surface)',
                                        borderColor: 'var(--border-subtle)',
                                        borderLeftWidth: '3px',
                                        borderLeftColor: accentColor,
                                        color: 'var(--text-primary)',
                                      }}
                                    >
                                      {blocker.status === 'manual_required' ? (
                                        <AlertTriangle
                                          className="mt-0.5 h-3.5 w-3.5 shrink-0"
                                          style={{ color: 'var(--status-warning-text)' }}
                                        />
                                      ) : (
                                        <ShieldAlert
                                          className="mt-0.5 h-3.5 w-3.5 shrink-0"
                                          style={{ color: 'var(--status-danger-text)' }}
                                        />
                                      )}
                                      <div className="min-w-0 leading-relaxed">
                                        <span className="font-semibold">{t('mig.blockerAction')}: </span>
                                        <span>{blocker.suggestedAction}</span>
                                      </div>
                                    </div>
                                  )}
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            ) : null
          ) : (
            /* VIEW 2: RECONCILIATION INSPECTOR & RETRY */
            <div className="space-y-4">
              {/* Retry & Sync Action Bar */}
              <div
                className="flex flex-wrap items-center justify-between gap-3 rounded-lg border px-4 py-3"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
              >
                <div className="min-w-0 text-xs" style={{ color: 'var(--text-secondary)' }}>
                  {currentJobWatermark
                    ? t('mig.syncHintWatermark', { watermark: formatDate(currentJobWatermark) })
                    : t('mig.syncHintFull')}
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button
                    size="sm"
                    variant="primary"
                    disabled={!canRetrySelectedFailedItems(selectedFailedIds) || isBusy}
                    onClick={() =>
                      retrySelectedMut.mutate({
                        sourceRepository: sourceRepositoryName,
                        itemIds: selectedFailedIds,
                      })
                    }
                  >
                    <RotateCcw className="h-3.5 w-3.5" />
                    {t('mig.retrySelectedBtn', { count: selectedFailedIds.length })}
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={failedTotal === 0 || isBusy}
                    onClick={() => retryAllMut.mutate(sourceRepositoryName)}
                  >
                    <RotateCcw className="h-3.5 w-3.5" />
                    {t('mig.retryAllFailedBtn', { count: failedTotal })}
                  </Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={isBusy}
                    onClick={() => syncMut.mutate(currentJobWatermark)}
                  >
                    <RefreshCw className={`h-3.5 w-3.5 ${syncMut.isPending ? 'motion-safe:animate-spin' : ''}`} />
                    {syncMut.isPending ? t('mig.syncing') : t('mig.syncBtn')}
                  </Button>
                </div>
              </div>

              {/* Filter Capsules */}
              <div
                className="space-y-2.5 rounded-lg border p-3.5"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
              >
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="mr-1 text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                    {t('mig.reconcileFilterKind')}:
                  </span>
                  <FilterCapsule
                    active={kindFilter === ''}
                    label={t('mig.filterAll')}
                    count={totalCountAll}
                    onClick={() => {
                      setKindFilter('');
                      setOffset(0);
                    }}
                  />
                  {MIGRATION_KINDS.map((kind) => (
                    <FilterCapsule
                      key={kind}
                      active={kindFilter === kind}
                      label={kindLabel(kind)}
                      count={kindCountMap.get(kind) ?? 0}
                      onClick={() => {
                        setKindFilter(kind);
                        setOffset(0);
                      }}
                    />
                  ))}
                </div>

                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="mr-1 text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                    {t('mig.reconcileFilterStatus')}:
                  </span>
                  <FilterCapsule
                    active={statusFilter === ''}
                    label={t('mig.filterAll')}
                    count={totalCountAll}
                    onClick={() => {
                      setStatusFilter('');
                      setOffset(0);
                    }}
                  />
                  {RECONCILIATION_STATUSES.map((st) => (
                    <FilterCapsule
                      key={st}
                      active={statusFilter === st}
                      label={recStatusLabel(st)}
                      count={statusCountMap.get(st) ?? 0}
                      tone={reconciliationTone(st)}
                      onClick={() => {
                        setStatusFilter(st);
                        setOffset(0);
                      }}
                    />
                  ))}
                </div>
              </div>

              {/* Reconciliation Table */}
              <div
                className="overflow-hidden rounded-lg border"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
              >
                {reconcileQuery.isLoading ? (
                  <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                    {t('common.loading')}
                  </div>
                ) : reconcileQuery.isError ? (
                  <div className="px-6 py-6 text-xs" style={{ color: 'var(--status-danger-text)' }}>
                    {reconcileQuery.error.message}
                  </div>
                ) : (
                  <>
                    <div className="overflow-x-auto">
                      <table className="w-full text-left text-[13px]">
                        <thead
                          className="border-b text-[11px] font-medium uppercase tracking-wider"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                            color: 'var(--text-muted)',
                          }}
                        >
                          <tr>
                            <th className="w-10 px-4 py-2.5">
                              {selectableFailedOnPage.length > 0 && (
                                <CustomCheckbox
                                  checked={allFailedOnPageSelected}
                                  ariaLabel={t('mig.selectAllFailed')}
                                  onToggle={toggleSelectAllFailedOnPage}
                                />
                              )}
                            </th>
                            <th className="whitespace-nowrap px-3 py-2.5">{t('mig.colKind')}</th>
                            <th className="px-3 py-2.5">{t('mig.colItemId')}</th>
                            <th className="whitespace-nowrap px-3 py-2.5">{t('mig.colRecStatus')}</th>
                            <th className="px-3 py-2.5">{t('mig.colReason')}</th>
                            <th className="whitespace-nowrap px-3 py-2.5 text-right">{t('mig.colRetries')}</th>
                            <th className="whitespace-nowrap px-4 py-2.5 text-right">{t('mig.colLastAttempt')}</th>
                          </tr>
                        </thead>
                        <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                          {reconcileItems.length === 0 ? (
                            <tr>
                              <td
                                colSpan={7}
                                className="px-6 py-10 text-center text-xs"
                                style={{ color: 'var(--text-muted)' }}
                              >
                                {t('mig.reconcileEmpty')}
                              </td>
                            </tr>
                          ) : (
                            reconcileItems.map((item) => {
                              const retryable = item.kind === 'asset' && item.status === 'failed';
                              const checked = retryable && selectedSet.has(item.itemId);
                              return (
                                <tr
                                  key={`${item.kind}:${item.itemId}`}
                                  className="lin-row align-top"
                                  style={{
                                    borderColor: 'var(--border-subtle)',
                                    backgroundColor: checked ? 'var(--accent-soft)' : undefined,
                                  }}
                                >
                                  <td className="px-4 py-2.5">
                                    {retryable ? (
                                      <CustomCheckbox
                                        checked={checked}
                                        ariaLabel={t('mig.selectRowAria', { id: item.itemId })}
                                        onToggle={() => toggleSelectFailed(item.itemId)}
                                      />
                                    ) : (
                                      <span className="inline-block h-4 w-4" />
                                    )}
                                  </td>
                                  <td className="whitespace-nowrap px-3 py-2.5">
                                    <span
                                      className="rounded border px-1.5 py-0.5 font-mono text-[10px]"
                                      style={{
                                        borderColor: 'var(--border-subtle)',
                                        backgroundColor: 'var(--bg-subtle)',
                                        color: 'var(--text-secondary)',
                                      }}
                                    >
                                      {kindLabel(item.kind)}
                                    </span>
                                  </td>
                                  <td className="min-w-[260px] max-w-md break-words px-3 py-2.5 font-mono text-xs" style={{ color: 'var(--text-primary)', overflowWrap: 'anywhere' }}>
                                    {item.itemId}
                                  </td>
                                  <td className="whitespace-nowrap px-3 py-2.5">
                                    <StatusBadge tone={reconciliationTone(item.status)}>
                                      {recStatusLabel(item.status)}
                                    </StatusBadge>
                                  </td>
                                  <td className="max-w-md space-y-1.5 px-3 py-2.5">
                                    {item.reason ? (
                                      <div className="break-words text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
                                        {item.reason}
                                      </div>
                                    ) : (
                                      <span style={{ color: 'var(--text-muted)' }}>—</span>
                                    )}
                                    {item.expression && (
                                      <pre
                                        className="overflow-x-auto whitespace-pre-wrap break-all rounded border px-2 py-1 font-mono text-[11px]"
                                        style={{
                                          backgroundColor: 'var(--bg-code)',
                                          borderColor: 'var(--border-subtle)',
                                          color: 'var(--text-code)',
                                        }}
                                      >
                                        {item.expression}
                                      </pre>
                                    )}
                                  </td>
                                  <td className="tabular-nums whitespace-nowrap px-3 py-2.5 text-right font-mono" style={{ color: 'var(--text-secondary)' }}>
                                    {item.retryCount}
                                  </td>
                                  <td className="tabular-nums whitespace-nowrap px-4 py-2.5 text-right text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                    {formatDate(item.lastAttemptAt)}
                                  </td>
                                </tr>
                              );
                            })
                          )}
                        </tbody>
                      </table>
                    </div>

                    {/* Pagination Footer */}
                    {(reconcileData?.total ?? 0) > RECONCILE_PAGE_SIZE && (
                      <div
                        className="flex items-center justify-between border-t px-4 py-2 text-[11px]"
                        style={{
                          backgroundColor: 'var(--bg-subtle)',
                          borderColor: 'var(--border-subtle)',
                          color: 'var(--text-muted)',
                        }}
                      >
                        <span className="tabular-nums">
                          {offset + 1}–{Math.min(offset + RECONCILE_PAGE_SIZE, reconcileData?.total ?? 0)} /{' '}
                          {reconcileData?.total ?? 0}
                        </span>
                        <div className="flex items-center gap-1.5">
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={offset === 0}
                            onClick={() => setOffset(Math.max(0, offset - RECONCILE_PAGE_SIZE))}
                          >
                            {t('search.prev')}
                          </Button>
                          <Button
                            size="sm"
                            variant="secondary"
                            disabled={offset + RECONCILE_PAGE_SIZE >= (reconcileData?.total ?? 0)}
                            onClick={() => setOffset(offset + RECONCILE_PAGE_SIZE)}
                          >
                            {t('search.next')}
                          </Button>
                        </div>
                      </div>
                    )}
                  </>
                )}
              </div>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

function KpiCell({
  label,
  value,
  color,
  compactValue = false,
}: {
  label: string;
  value: string;
  color?: string;
  compactValue?: boolean;
}) {
  return (
    <div className="px-4 py-3" style={{ borderColor: 'var(--border-subtle)' }}>
      <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
        {label}
      </div>
      <div
        className={`tabular-nums mt-1 font-semibold ${
          compactValue ? 'font-mono text-[11px] leading-5 whitespace-normal' : 'text-lg'
        }`}
        style={{ color: color ?? 'var(--text-primary)' }}
        title={value}
      >
        {value}
      </div>
    </div>
  );
}

function FilterCapsule({
  active,
  label,
  count,
  tone,
  onClick,
}: {
  active: boolean;
  label: string;
  count: number;
  tone?: StatusTone;
  onClick: () => void;
}) {
  const dotColor =
    tone === 'success'
      ? 'var(--status-success-base)'
      : tone === 'danger'
        ? 'var(--status-danger-base)'
        : tone === 'warning'
          ? 'var(--status-warning-base)'
          : tone === 'info'
            ? 'var(--status-info-base)'
            : undefined;

  return (
    <button
      type="button"
      onClick={onClick}
      className="inline-flex cursor-pointer items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-medium transition-colors"
      style={{
        borderColor: active ? 'var(--accent)' : 'var(--border-subtle)',
        backgroundColor: active ? 'var(--accent-soft)' : 'var(--bg-subtle)',
        color: active ? 'var(--accent-text)' : 'var(--text-secondary)',
      }}
    >
      {dotColor && (
        <span className="h-1.5 w-1.5 shrink-0 rounded-full" style={{ backgroundColor: dotColor }} />
      )}
      <span>{label}</span>
      <span
        className="tabular-nums rounded px-1 text-[10px]"
        style={{
          backgroundColor: active ? 'var(--bg-surface)' : 'var(--bg-active)',
          color: active ? 'var(--accent-text)' : 'var(--text-muted)',
        }}
      >
        {count}
      </span>
    </button>
  );
}

function CustomCheckbox({
  checked,
  ariaLabel,
  onToggle,
}: {
  checked: boolean;
  ariaLabel: string;
  onToggle: () => void;
}) {
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={checked}
      aria-label={ariaLabel}
      onClick={onToggle}
      className="flex h-4 w-4 cursor-pointer items-center justify-center rounded border transition-colors"
      style={{
        backgroundColor: checked ? 'var(--accent)' : 'var(--bg-surface)',
        borderColor: checked ? 'var(--accent)' : 'var(--border-strong)',
        color: '#ffffff',
      }}
    >
      {checked && <Check className="h-3 w-3 stroke-[2.5]" />}
    </button>
  );
}
