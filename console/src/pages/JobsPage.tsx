import { Fragment, useState, type FormEvent } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  ListChecks,
  Play,
  Plus,
  RefreshCw,
  RotateCcw,
  X,
  XCircle,
} from 'lucide-react';
import {
  cancelJob,
  enqueueJob,
  listJobs,
  listRepositories,
  retryJob,
  setJobAcknowledgement,
} from '../client/sdk.gen';
import type { AsyncJob } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { NumberInput } from '../components/ui/NumberInput';
import { PageHeader } from '../components/ui/PageHeader';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge, type StatusTone } from '../components/ui/StatusBadge';
import { AppSwitch } from '../components/ui/Switch';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

const JOB_KINDS = [
  'blob_gc',
  'retention_run',
  'retention_impact',
  'metadata_reindex',
  'vulnerability_scan',
  'webhook_delivery',
  'migration_sync',
] as const;

const JOB_STATUSES = [
  'queued',
  'running',
  'succeeded',
  'dead_letter',
  'failed',
  'canceled',
] as const;

type JobKind = (typeof JOB_KINDS)[number];
type JobStatus = (typeof JOB_STATUSES)[number];

function statusTone(status: AsyncJob['status']): StatusTone {
  switch (status) {
    case 'succeeded':
      return 'success';
    case 'running':
      return 'warning';
    case 'queued':
      return 'info';
    case 'dead_letter':
    case 'failed':
      return 'danger';
    case 'canceled':
    default:
      return 'neutral';
  }
}

function statusDotColor(status: AsyncJob['status']): string {
  switch (status) {
    case 'succeeded':
      return 'var(--status-success-base)';
    case 'running':
      return 'var(--status-warning-base)';
    case 'queued':
      return 'var(--status-info-base)';
    case 'dead_letter':
    case 'failed':
      return 'var(--status-danger-base)';
    case 'canceled':
    default:
      return 'var(--text-muted)';
  }
}

const JOB_PAGE_SIZE = 100;
const attentionFilters = ['', 'open', 'acknowledged'] as const;
type AttentionFilter = typeof attentionFilters[number];

export function JobsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [params, setParams] = useSearchParams();
  const [kindFilter, setKindFilter] = useState<'__all__' | JobKind>(params.get('kind') === 'blob_gc' ? 'blob_gc' : '__all__');
  const [statusFilter, setStatusFilter] = useState<'' | JobStatus>('');
  const rawAttention = params.get('attention');
  const attention = rawAttention === 'open' || rawAttention === 'acknowledged' ? rawAttention : '';
  const [page, setPage] = useState(0);
  const [archiveTarget, setArchiveTarget] = useState<AsyncJob | null>(null);
  const [archiveReason, setArchiveReason] = useState('');
  const [reopenTarget, setReopenTarget] = useState<AsyncJob | null>(null);
  const changeAttention = (value: AttentionFilter) => {
    const next = new URLSearchParams(params);
    if (value) next.set('attention', value); else next.delete('attention');
    setParams(next);
    setPage(0);
    setStatusFilter('');
    setExpandedId('');
  };
  const [expandedId, setExpandedId] = useState(params.get('job') ?? '');
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [pendingCancelJob, setPendingCancelJob] = useState<AsyncJob | null>(null);
  const [confirmLiveEnqueue, setConfirmLiveEnqueue] = useState(false);

  // Dispatch modal form state
  const [enqueueKind, setEnqueueKind] = useState<'blob_gc' | 'metadata_reindex' | 'retention_run'>('blob_gc');
  const [targetRepoId, setTargetRepoId] = useState('');
  const [dryRun, setDryRun] = useState(true);
  const [gcLimit, setGcLimit] = useState(500);

  const jobsQuery = useQuery({
    queryKey: ['jobs', kindFilter, attention ? '' : statusFilter, attention, page],
    refetchInterval: (q) => {
      const items = q.state.data?.items ?? [];
      return items.some((j) => j.status === 'queued' || j.status === 'running') ? 3000 : false;
    },
    queryFn: async () =>
      unwrap(
        await listJobs({
          query: {
            kind: kindFilter === '__all__' ? undefined : kindFilter,
            status: attention ? undefined : statusFilter || undefined,
            attention: attention || undefined,
            limit: JOB_PAGE_SIZE,
            offset: page * JOB_PAGE_SIZE,
          },
        }),
      ),
  });

  const reposQuery = useQuery({
    queryKey: ['repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const enqueueMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await enqueueJob({
          body: {
            kind: enqueueKind,
            repoId: enqueueKind === 'blob_gc' ? undefined : targetRepoId || undefined,
            dryRun: enqueueKind === 'metadata_reindex' ? undefined : enqueueKind === 'retention_run' || dryRun,
            limit: enqueueKind === 'blob_gc' ? gcLimit : undefined,
          },
        }),
      ),
    onSuccess: (created) => {
      setExpandedId(created.id);
      setDispatchOpen(false);
      setConfirmLiveEnqueue(false);
      toast.success(t('toast.jobEnqueued'));
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const retryMut = useMutation({
    mutationFn: async (id: string) => unwrap(await retryJob({ path: { id } })),
    onSuccess: () => {
      toast.success(t('toast.jobRetried'));
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const cancelMut = useMutation({
    mutationFn: async (id: string) => unwrap(await cancelJob({ path: { id } })),
    onSuccess: () => {
      setPendingCancelJob(null);
      toast.success(t('toast.jobCanceled'));
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const acknowledgement = useMutation({
    mutationFn: async ({ job, acknowledged, reason }: { job: AsyncJob; acknowledged: boolean; reason?: string }) =>
      unwrap(await setJobAcknowledgement({ path: { id: job.id }, body: { acknowledged, reason, expectedUpdatedAt: job.updatedAt } })),
    onSuccess: (_, input) => {
      setArchiveTarget(null);
      setReopenTarget(null);
      setArchiveReason('');
      if (attention) setPage(0);
      toast.success(t(input.acknowledged ? 'jobs.archivedToast' : 'jobs.reopenedToast'));
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (err) => {
      toast.apiError(err);
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
  });

  const jobs = jobsQuery.data?.items ?? [];
  const totalJobs = jobsQuery.data?.total ?? 0;
  const repos = reposQuery.data?.items ?? [];
  const repoMap = new Map(repos.map((r) => [r.id, r]));
  const hasLiveJobs = jobs.some((j) => j.status === 'queued' || j.status === 'running');

  const kindLabel = (kind: string): string => {
    switch (kind) {
      case 'blob_gc':
        return t('jobs.kind.blob_gc');
      case 'retention_impact':
        return t('jobs.kind.retention_impact');
      case 'retention_run':
        return t('jobs.kind.retention_run');
      case 'metadata_reindex':
        return t('jobs.kind.metadata_reindex');
      case 'vulnerability_scan':
        return t('jobs.kind.vulnerability_scan');
      case 'webhook_delivery':
        return t('jobs.kind.webhook_delivery');
      case 'migration_sync':
        return t('jobs.kind.migration_sync');
      default:
        return kind;
    }
  };

  const statusLabel = (status: AsyncJob['status']): string => {
    switch (status) {
      case 'queued':
        return t('jobs.status.queued');
      case 'running':
        return t('jobs.status.running');
      case 'succeeded':
        return t('jobs.status.succeeded');
      case 'failed':
        return t('jobs.status.failed');
      case 'dead_letter':
        return t('jobs.status.dead_letter');
      case 'canceled':
        return t('jobs.status.canceled');
      default:
        return status;
    }
  };

  const handleDispatch = (e: FormEvent) => {
    e.preventDefault();
    if (enqueueKind !== 'blob_gc' && !targetRepoId) return;
    if (enqueueKind === 'blob_gc' && !dryRun) {
      setConfirmLiveEnqueue(true);
      return;
    }
    enqueueMut.mutate();
  };

  return (
    <div>
      <PageHeader
        title={t('jobs.title')}
        subtitle={t('jobs.subtitle')}
        meta={
          hasLiveJobs ? (
            <StatusBadge tone="warning" pulse>
              {t('jobs.livePolling')}
            </StatusBadge>
          ) : undefined
        }
        actions={
          <>
            <Button size="sm" variant="secondary" onClick={() => void jobsQuery.refetch()}>
              <RefreshCw className={`h-3.5 w-3.5 ${jobsQuery.isFetching ? 'animate-spin' : ''}`} />
              {t('common.refresh')}
            </Button>
            <Button size="sm" variant="primary" onClick={() => setDispatchOpen(true)}>
              <Plus className="h-3.5 w-3.5" />
              {t('jobs.dispatchBtn')}
            </Button>
          </>
        }
      />

      <Modal open={dispatchOpen} onOpenChange={setDispatchOpen} title={t('jobs.enqueueTitle')} size="md">
        <form onSubmit={handleDispatch} className="space-y-3.5">
          <AppSelect
            label={t('jobs.fieldKind')}
            value={enqueueKind}
            onValueChange={(v) => {
              if (v === 'blob_gc' || v === 'metadata_reindex' || v === 'retention_run') {
                setEnqueueKind(v);
                if (v === 'retention_run' && repos.some((r) => r.id === targetRepoId && r.type === 'group')) setTargetRepoId('');
              }
            }}
            options={[
              { value: 'blob_gc', label: t('jobs.kind.blob_gc') },
              { value: 'metadata_reindex', label: t('jobs.kind.metadata_reindex') },
              { value: 'retention_run', label: t('jobs.kind.retention_run') },
            ]}
          />

          {enqueueKind !== 'blob_gc' && (
            <AppSelect
              searchable
              label={t('jobs.fieldRepo')}
              value={targetRepoId}
              onValueChange={setTargetRepoId}
              placeholder={t('jobs.selectRepo')}
              options={repos.filter((r) => enqueueKind !== 'retention_run' || r.type !== 'group').map((r) => ({
                value: r.id,
                label: r.name,
                description: `${r.format} · ${r.type}`,
              }))}
            />
          )}

          {enqueueKind === 'blob_gc' && (
            <NumberInput
              label={t('jobs.fieldLimit')}
              value={gcLimit}
              onChange={setGcLimit}
              min={1}
              max={2000}
              step={100}
              unit="blobs"
            />
          )}

          {enqueueKind === 'retention_run' && (
            <p className="text-xs text-[var(--text-secondary)]">
              {t('retention.jobsPreview')}{' '}
              {targetRepoId && <Link className="text-[var(--accent)] hover:underline"
                to={`/repositories/${targetRepoId}?tab=retention`}>{t('repoDetail.tabRetention')}</Link>}
            </p>
          )}
          {enqueueKind === 'blob_gc' && (
            <div className="border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
              <AppSwitch
                checked={dryRun}
                onCheckedChange={setDryRun}
                label={t('jobs.fieldDryRun')}
              />
            </div>
          )}

          {enqueueMut.isError && (
            <div
              className="rounded-md border px-2.5 py-2 text-xs"
              style={{
                backgroundColor: 'var(--status-danger-bg)',
                borderColor: 'var(--status-danger-border)',
                color: 'var(--status-danger-text)',
              }}
            >
              {enqueueMut.error.message}
            </div>
          )}

          <div className="flex justify-end gap-2 pt-1">
            <Button type="button" variant="secondary" onClick={() => setDispatchOpen(false)}>
              {t('common.cancel')}
            </Button>
            <Button
              type="submit"
              variant="primary"
              disabled={enqueueMut.isPending || (enqueueKind !== 'blob_gc' && !targetRepoId)}
            >
              <Play className="h-3.5 w-3.5" />
              {enqueueMut.isPending ? t('jobs.enqueuing') : t('jobs.enqueueBtn')}
            </Button>
          </div>
        </form>
      </Modal>

      <div role="group" aria-label={t('jobs.attentionFilter')} className="flex flex-wrap gap-1.5 border-b border-[var(--border-subtle)] px-4 py-2 md:px-6">
        {attentionFilters.map((value) => <Button key={value} type="button" size="sm" variant={attention === value ? 'secondary' : 'ghost'}
          aria-pressed={attention === value} onClick={() => changeAttention(value)}>
          {t(value === 'open' ? 'jobs.openFailures' : value === 'acknowledged' ? 'jobs.archivedFailures' : 'jobs.allJobs')}
        </Button>)}
      </div>
      {/* Compact single-row filter bar */}
      <div className="lin-toolbar flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex flex-wrap items-center gap-2">
          <AppSelect
            value={kindFilter}
            onValueChange={(v) => {
              if (v === '__all__' || (JOB_KINDS as readonly string[]).includes(v)) {
                setKindFilter(v as '__all__' | JobKind);
                setPage(0);
              }
            }}
            className="w-48"
            options={[
              { value: '__all__', label: t('jobs.allKinds') },
              ...JOB_KINDS.map((k) => ({ value: k, label: kindLabel(k) })),
            ]}
          />

          {!attention && <div
            className="inline-flex flex-wrap rounded-md border p-0.5"
            style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
          >
            <button
              type="button"
              onClick={() => { setStatusFilter(''); setPage(0); }}
              className="h-6.5 cursor-pointer rounded px-2 text-xs font-medium transition-colors"
              style={{
                backgroundColor: statusFilter === '' ? 'var(--bg-active)' : 'transparent',
                color: statusFilter === '' ? 'var(--text-primary)' : 'var(--text-muted)',
              }}
            >
              {t('jobs.allStatuses')}
            </button>
            {JOB_STATUSES.map((s) => {
              const active = statusFilter === s;
              return (
                <button
                  key={s}
                  type="button"
                  onClick={() => { setStatusFilter(s); setPage(0); }}
                  className="inline-flex h-6.5 cursor-pointer items-center gap-1.5 rounded px-2 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                    color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                  }}
                >
                  <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: statusDotColor(s) }} />
                  <span>{statusLabel(s)}</span>
                </button>
              );
            })}
          </div>}
        </div>

        {(kindFilter !== '__all__' || statusFilter !== '') && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setKindFilter('__all__');
              setStatusFilter('');
              setPage(0);
            }}
          >
            <X className="h-3 w-3" />
            {t('common.clearFilters')}
          </Button>
        )}
      </div>

      {/* Full-bleed Jobs table */}
      {jobsQuery.isError ? (
        <ErrorState error={jobsQuery.error} onRetry={() => void jobsQuery.refetch()} />
      ) : (
        <div className="lin-records overflow-x-auto">
          <table className="w-full text-left text-[13px]">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="w-8 whitespace-nowrap px-4 py-2.5" />
                <th className="whitespace-nowrap px-2 py-2.5">{t('jobs.colKind')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('jobs.colStatus')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('jobs.colTarget')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('jobs.colAttempts')}</th>
                <th className="hidden whitespace-nowrap px-4 py-2.5 md:table-cell">{t('jobs.colWorker')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('jobs.colUpdated')}</th>
                <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {jobsQuery.isLoading ? (
                <TableSkeleton rows={5} columns={8} />
              ) : jobs.length === 0 ? (
                <tr>
                  <td colSpan={8}>
                    <EmptyState icon={<ListChecks className="h-4 w-4" />} title={t(attention === 'open' ? 'jobs.noOpenFailures' : 'jobs.empty')} />
                  </td>
                </tr>
              ) : (
              jobs.map((job) => {
                const expanded = expandedId === job.id;
                const linkedRepo = job.repoId ? repoMap.get(job.repoId) : undefined;
                const failed = job.status === 'failed' || job.status === 'dead_letter';
                const archived = failed && Boolean(job.acknowledgedAt);
                const retryAllowed = job.kind !== 'retention_run' ||
                  (typeof job.payload === 'object' && job.payload !== null && 'dryRun' in job.payload && job.payload.dryRun === true);
                const background = job.kind === 'retention_run' && retryAllowed && job.repoId;
                const canRetry = retryAllowed && ((failed && !archived) || job.status === 'canceled');
                const canCancel = job.status === 'queued' || job.status === 'running';

                return (
                  <Fragment key={job.id}>
                    <tr
                      className="lin-row cursor-pointer"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: expanded ? 'var(--bg-hover)' : undefined,
                      }}
                      onClick={() => setExpandedId(expanded ? '' : job.id)}
                    >
                      <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {expanded ? (
                          <ChevronDown className="h-3.5 w-3.5" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5" />
                        )}
                      </td>
                      <td className="px-2 py-2.5">
                        <div className="font-medium" style={{ color: 'var(--text-primary)' }}>
                          {kindLabel(job.kind)}
                        </div>
                        <div className="font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                          {job.id.slice(0, 8)}
                        </div>
                      </td>
                      <td className="whitespace-nowrap px-4 py-2.5">
                        <StatusBadge
                          tone={archived ? 'neutral' : statusTone(job.status)}
                          variant="dot"
                          pulse={job.status === 'running'}
                        >
                          {statusLabel(job.status)}
                        </StatusBadge>
                        {archived && <span className="ml-1.5 text-[11px] text-[var(--text-muted)]">{t('jobs.archivedBadge')}</span>}
                      </td>
                      <td data-label={t('jobs.colTarget')} className="px-4 py-2.5">
                        {job.bindingImpact ? (
                          <Link to={`/retention?impactJob=${job.id}`} onClick={(e) => e.stopPropagation()}
                            className="text-xs text-[var(--accent-text)] hover:underline">
                            {t('impact.view')} · {job.bindingImpact.completed}/{job.bindingImpact.change.repoIds?.length}
                          </Link>
                        ) : linkedRepo ? (
                          <Link
                            to={background ? `/repositories/${linkedRepo.id}?tab=retention&previewJob=${job.id}` : `/repositories/${linkedRepo.id}`}
                            onClick={(e) => e.stopPropagation()}
                            className="font-mono text-[11px] font-medium hover:underline"
                            style={{ color: 'var(--text-primary)' }}
                          >
                            {linkedRepo.name}
                          </Link>
                        ) : job.repoId ? (
                          <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {job.repoId.slice(0, 8)}
                          </span>
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>—</span>
                        )}
                      </td>
                      <td data-label={t('jobs.colAttempts')} className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                        {job.attempts} / {job.maxAttempts}
                      </td>
                      <td data-label={t('jobs.colWorker')} className="hidden px-4 py-2.5 font-mono text-[11px] md:table-cell" style={{ color: 'var(--text-muted)' }}>
                        {job.lockedBy || '—'}
                      </td>
                      <td data-label={t('jobs.colUpdated')} className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {formatDate(job.updatedAt)}
                      </td>
                      <td
                        className="whitespace-nowrap px-6 py-2.5 text-right"
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="inline-flex items-center gap-1.5">
                          {canRetry && (
                            <Button
                              size="sm"
                              variant="secondary"
                              disabled={retryMut.isPending}
                              onClick={() => retryMut.mutate(job.id)}
                            >
                              <RotateCcw className="h-3 w-3" />
                              {t('jobs.retry')}
                            </Button>
                          )}
                          {failed && <Button size="sm" variant="ghost" disabled={acknowledgement.isPending}
                            onClick={() => {
                              acknowledgement.reset();
                              if (archived) setReopenTarget(job);
                              else { setArchiveReason(''); setArchiveTarget(job); }
                            }}>
                            {t(archived ? 'jobs.reopenAlert' : 'jobs.archiveAlert')}
                          </Button>}
                          {canCancel && (
                            <Button
                              size="sm"
                              variant="danger"
                              disabled={cancelMut.isPending}
                              onClick={() => setPendingCancelJob(job)}
                            >
                              <XCircle className="h-3 w-3" />
                              {t('jobs.cancel')}
                            </Button>
                          )}
                        </div>
                      </td>
                    </tr>

                    {expanded && (
                      <tr style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                        <td colSpan={8} className="px-6 py-4">
                          <div className="mb-3 flex flex-wrap items-center justify-between gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            <span>
                              {t('jobs.detailMeta', {
                                actor: job.createdBy || 'system',
                                runAfter: formatDate(job.runAfter),
                              })}
                            </span>
                            <span className="inline-flex items-center gap-1 font-mono">
                              <span>{job.id}</span>
                              <CopyButton value={job.id} />
                            </span>
                          </div>

                          {archived && <div className="mb-3 rounded-md border border-[var(--border-subtle)] bg-[var(--bg-surface)] px-3 py-2 text-xs">
                            <p className="font-medium">{t('jobs.archivedBy', { actor: job.acknowledgedBy ?? '—', time: formatDate(job.acknowledgedAt) })}</p>
                            <p className="mt-1 break-words text-[var(--text-muted)]">{job.acknowledgementReason}</p>
                          </div>}
                          {job.lastError && (
                            <div
                              className="mb-3 rounded-md border px-3 py-2 text-xs"
                              style={{
                                backgroundColor: archived ? 'var(--bg-surface)' : 'var(--status-danger-bg)',
                                borderColor: archived ? 'var(--border-subtle)' : 'var(--status-danger-border)',
                                color: archived ? 'var(--text-secondary)' : 'var(--status-danger-text)',
                              }}
                            >
                              <div className="mb-0.5 font-medium">{t('jobs.detailError')}</div>
                              <div className="font-mono break-all">{job.lastError}</div>
                            </div>
                          )}

                          {background ? <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                            <span className="text-[var(--text-secondary)]">{job.retentionPreview
                              ? t('background.jobSummary', { scanned: job.retentionPreview.scanned, count: job.retentionPreview.candidateCount })
                              : t('background.readOnly')}</span>
                            <Link className="font-medium text-[var(--accent-text)] hover:underline"
                              to={`/repositories/${background}?tab=retention&previewJob=${job.id}`}>{t('background.view')}</Link>
                          </div> : (() => {
                            const hasResult =
                              job.result !== null &&
                              job.result !== undefined &&
                              (typeof job.result !== 'object' ||
                                Object.keys(job.result as Record<string, unknown>).length > 0);
                            return (
                              <div className={`grid grid-cols-1 gap-3 ${hasResult ? 'md:grid-cols-2' : ''}`}>
                                <div>
                                  <div className="mb-1 text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                                    {t('jobs.detailPayload')}
                                  </div>
                                  <pre
                                    className="max-h-48 overflow-auto rounded-md border p-2.5 font-mono text-[11px]"
                                    style={{
                                      backgroundColor: 'var(--bg-code)',
                                      borderColor: 'var(--border-subtle)',
                                      color: 'var(--text-code)',
                                    }}
                                  >
                                    {JSON.stringify(job.payload ?? {}, null, 2)}
                                  </pre>
                                </div>
                                {hasResult && (
                                  <div>
                                    <div className="mb-1 text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                                      {t('jobs.detailResult')}
                                    </div>
                                    <pre
                                      className="max-h-48 overflow-auto rounded-md border p-2.5 font-mono text-[11px]"
                                      style={{
                                        backgroundColor: 'var(--bg-code)',
                                        borderColor: 'var(--border-subtle)',
                                        color: 'var(--text-code)',
                                      }}
                                    >
                                      {JSON.stringify(job.result, null, 2)}
                                    </pre>
                                  </div>
                                )}
                              </div>
                            );
                          })()}
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })
              )}
            </tbody>
          </table>
        </div>
      )}

      {(page > 0 || totalJobs > JOB_PAGE_SIZE) && (
        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] px-6 py-2 text-xs">
          <span>{t('jobs.pageCount', { page: page + 1, total: totalJobs })}</span>
          <div className="flex gap-2">
            <Button size="sm" variant="secondary" disabled={page === 0 || jobsQuery.isFetching}
              onClick={() => { setPage(page - 1); setExpandedId(''); }}>{t('jobs.previousPage')}</Button>
            <Button size="sm" variant="secondary" disabled={(page + 1) * JOB_PAGE_SIZE >= totalJobs || jobsQuery.isFetching}
              onClick={() => { setPage(page + 1); setExpandedId(''); }}>{t('jobs.nextPage')}</Button>
          </div>
        </div>
      )}

      <Modal open={Boolean(archiveTarget)} title={t('jobs.archiveAlert')} description={t('jobs.archiveHint')}
        onOpenChange={(open) => { if (!open && !acknowledgement.isPending) setArchiveTarget(null); }}>
        <form className="space-y-3" onSubmit={(event) => {
          event.preventDefault();
          if (archiveTarget && archiveReason.trim() && !acknowledgement.isPending && !acknowledgement.isError) {
            acknowledgement.mutate({ job: archiveTarget, acknowledged: true, reason: archiveReason.trim() });
          }
        }}>
          <p className="font-mono text-xs text-[var(--text-muted)]">{archiveTarget?.id}</p>
          <TextInput label={t('jobs.archiveReason')} value={archiveReason} onChange={setArchiveReason} maxLength={500} />
          {acknowledgement.error && <p role="alert" className="text-xs text-[var(--status-danger-text)]">{acknowledgement.error.message}</p>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="secondary" disabled={acknowledgement.isPending} onClick={() => setArchiveTarget(null)}>{t('common.cancel')}</Button>
            <Button type="submit" disabled={!archiveReason.trim() || acknowledgement.isPending || acknowledgement.isError}>{t('jobs.archiveAlert')}</Button>
          </div>
        </form>
      </Modal>

      <ConfirmDialog open={Boolean(reopenTarget)} title={t('jobs.reopenAlert')} description={t('jobs.reopenHint')}
        targetName={reopenTarget?.id} confirmLabel={t('jobs.reopenAlert')} variant="primary"
        loading={acknowledgement.isPending} confirmDisabled={acknowledgement.isError}
        onOpenChange={(open) => { if (!open && !acknowledgement.isPending) setReopenTarget(null); }}
        onConfirm={() => { if (reopenTarget) acknowledgement.mutate({ job: reopenTarget, acknowledged: false }); }} />

      <ConfirmDialog
        open={Boolean(pendingCancelJob)}
        onOpenChange={(open) => {
          if (!open) setPendingCancelJob(null);
        }}
        title={t('confirm.cancelJobTitle')}
        description={t('confirm.cancelJobDesc')}
        targetName={pendingCancelJob ? `${kindLabel(pendingCancelJob.kind)} (${pendingCancelJob.id.slice(0, 8)})` : undefined}
        confirmLabel={t('jobs.cancel')}
        loading={cancelMut.isPending}
        onConfirm={() => {
          if (pendingCancelJob) cancelMut.mutate(pendingCancelJob.id);
        }}
      />

      <ConfirmDialog
        open={confirmLiveEnqueue}
        onOpenChange={setConfirmLiveEnqueue}
        title={t('confirm.enqueueLiveJobTitle')}
        description={t('confirm.enqueueLiveJobDesc')}
        impact={t('confirm.runBlobGcImpact')}
        confirmCheckboxLabel={t('confirm.irreversibleAck')}
        confirmLabel={t('jobs.enqueueBtn')}
        loading={enqueueMut.isPending}
        onConfirm={() => enqueueMut.mutate()}
      />
    </div>
  );
}
