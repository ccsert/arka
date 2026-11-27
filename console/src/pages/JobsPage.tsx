import { Fragment, useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import * as Dialog from '@radix-ui/react-dialog';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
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
} from '../client/sdk.gen';
import type { AsyncJob } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { ConfirmDialog } from '../components/ui/ConfirmDialog';
import { CopyButton } from '../components/ui/CopyButton';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

const JOB_KINDS = [
  'blob_gc',
  'retention_run',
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

function statusColor(status: AsyncJob['status']): string {
  switch (status) {
    case 'succeeded':
      return '#10b981';
    case 'running':
      return '#f59e0b';
    case 'queued':
      return '#3b82f6';
    case 'dead_letter':
    case 'failed':
      return '#f43f5e';
    case 'canceled':
    default:
      return '#71717a';
  }
}

export function JobsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();

  const [kindFilter, setKindFilter] = useState<'__all__' | JobKind>('__all__');
  const [statusFilter, setStatusFilter] = useState<'' | JobStatus>('');
  const [expandedId, setExpandedId] = useState('');
  const [dispatchOpen, setDispatchOpen] = useState(false);
  const [pendingCancelJob, setPendingCancelJob] = useState<AsyncJob | null>(null);
  const [confirmLiveEnqueue, setConfirmLiveEnqueue] = useState(false);

  // Dispatch modal form state
  const [enqueueKind, setEnqueueKind] = useState<'blob_gc' | 'metadata_reindex' | 'retention_run'>('blob_gc');
  const [targetRepoId, setTargetRepoId] = useState('');
  const [dryRun, setDryRun] = useState(true);
  const [gcLimit, setGcLimit] = useState(500);

  const jobsQuery = useQuery({
    queryKey: ['jobs', kindFilter, statusFilter],
    refetchInterval: (q) => {
      const items = q.state.data?.items ?? [];
      return items.some((j) => j.status === 'queued' || j.status === 'running') ? 3000 : false;
    },
    queryFn: async () =>
      unwrap(
        await listJobs({
          query: {
            kind: kindFilter === '__all__' ? undefined : kindFilter,
            status: statusFilter || undefined,
            limit: 100,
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
            dryRun: enqueueKind === 'metadata_reindex' ? undefined : dryRun,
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

  const jobs = jobsQuery.data?.items ?? [];
  const repos = reposQuery.data?.items ?? [];
  const repoMap = new Map(repos.map((r) => [r.id, r]));
  const hasLiveJobs = jobs.some((j) => j.status === 'queued' || j.status === 'running');

  const kindLabel = (kind: string): string => {
    switch (kind) {
      case 'blob_gc':
        return t('jobs.kind.blob_gc');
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
    if (enqueueKind !== 'metadata_reindex' && !dryRun) {
      setConfirmLiveEnqueue(true);
      return;
    }
    enqueueMut.mutate();
  };

  return (
    <div>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('jobs.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('jobs.subtitle')}
          </p>
        </div>

        <div className="flex items-center gap-2">
          {hasLiveJobs && (
            <span
              className="inline-flex items-center gap-1.5 rounded-md border px-2 py-1 text-[11px]"
              style={{
                borderColor: 'var(--border-subtle)',
                backgroundColor: 'var(--bg-subtle)',
                color: 'var(--text-secondary)',
              }}
            >
              <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-amber-500" />
              {t('jobs.livePolling')}
            </span>
          )}
          <Button size="sm" variant="secondary" onClick={() => void jobsQuery.refetch()}>
            <RefreshCw className={`h-3.5 w-3.5 ${jobsQuery.isFetching ? 'animate-spin' : ''}`} />
            {t('common.refresh')}
          </Button>
          <Dialog.Root open={dispatchOpen} onOpenChange={setDispatchOpen}>
            <Dialog.Trigger asChild>
              <Button size="sm" variant="primary">
                <Plus className="h-3.5 w-3.5" />
                {t('jobs.dispatchBtn')}
              </Button>
            </Dialog.Trigger>
            <Dialog.Portal>
              <Dialog.Overlay className="fixed inset-0 z-40 bg-black/45" />
              <Dialog.Content className="lin-dialog fixed top-1/2 left-1/2 z-50 max-h-[88vh] w-full max-w-md -translate-x-1/2 -translate-y-1/2 overflow-y-auto rounded-xl p-5">
                <div className="mb-4 flex items-center justify-between">
                  <Dialog.Title className="text-sm font-semibold" style={{ color: 'var(--text-primary)' }}>
                    {t('jobs.enqueueTitle')}
                  </Dialog.Title>
                  <Dialog.Close className="cursor-pointer rounded p-1 hover:bg-[var(--bg-hover)]" style={{ color: 'var(--text-muted)' }}>
                    <X className="h-4 w-4" />
                  </Dialog.Close>
                </div>

                <form onSubmit={handleDispatch} className="space-y-3.5">
                  <AppSelect
                    label={t('jobs.fieldKind')}
                    value={enqueueKind}
                    onValueChange={(v) => {
                      if (v === 'blob_gc' || v === 'metadata_reindex' || v === 'retention_run') {
                        setEnqueueKind(v);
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
                      label={t('jobs.fieldRepo')}
                      value={targetRepoId}
                      onValueChange={setTargetRepoId}
                      placeholder={t('jobs.selectRepo')}
                      options={repos.map((r) => ({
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
                      max={10000}
                      step={100}
                      unit="blobs"
                    />
                  )}

                  {enqueueKind !== 'metadata_reindex' && (
                    <div className="border-t pt-3" style={{ borderColor: 'var(--border-subtle)' }}>
                      <AppSwitch
                        checked={dryRun}
                        onCheckedChange={setDryRun}
                        label={t('jobs.fieldDryRun')}
                      />
                    </div>
                  )}

                  {enqueueMut.isError && (
                    <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
                      {enqueueMut.error.message}
                    </div>
                  )}

                  <div className="flex justify-end gap-2 pt-1">
                    <Dialog.Close asChild>
                      <Button type="button" variant="secondary">
                        {t('common.cancel')}
                      </Button>
                    </Dialog.Close>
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
              </Dialog.Content>
            </Dialog.Portal>
          </Dialog.Root>
        </div>
      </div>

      {/* Compact single-row filter bar */}
      <div
        className="flex flex-wrap items-center justify-between gap-2.5 border-b px-6 py-2.5"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="flex flex-wrap items-center gap-2">
          <AppSelect
            value={kindFilter}
            onValueChange={(v) => {
              if (v === '__all__' || (JOB_KINDS as readonly string[]).includes(v)) {
                setKindFilter(v as '__all__' | JobKind);
              }
            }}
            className="w-48"
            options={[
              { value: '__all__', label: t('jobs.allKinds') },
              ...JOB_KINDS.map((k) => ({ value: k, label: kindLabel(k) })),
            ]}
          />

          <div
            className="inline-flex flex-wrap rounded-md border p-0.5"
            style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
          >
            <button
              type="button"
              onClick={() => setStatusFilter('')}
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
                  onClick={() => setStatusFilter(s)}
                  className="inline-flex h-6.5 cursor-pointer items-center gap-1.5 rounded px-2 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                    color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                  }}
                >
                  <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: statusColor(s) }} />
                  <span>{statusLabel(s)}</span>
                </button>
              );
            })}
          </div>
        </div>

        {(kindFilter !== '__all__' || statusFilter !== '') && (
          <Button
            size="sm"
            variant="ghost"
            onClick={() => {
              setKindFilter('__all__');
              setStatusFilter('');
            }}
          >
            <X className="h-3 w-3" />
            {t('common.clearFilters')}
          </Button>
        )}
      </div>

      {/* Full-bleed Jobs table */}
      <div className="overflow-x-auto">
        <table className="w-full text-left text-xs">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="w-8 px-4 py-2.5" />
              <th className="px-2 py-2.5">{t('jobs.colKind')}</th>
              <th className="px-4 py-2.5">{t('jobs.colStatus')}</th>
              <th className="px-4 py-2.5">{t('jobs.colTarget')}</th>
              <th className="px-4 py-2.5">{t('jobs.colAttempts')}</th>
              <th className="px-4 py-2.5">{t('jobs.colWorker')}</th>
              <th className="px-4 py-2.5">{t('jobs.colUpdated')}</th>
              <th className="px-6 py-2.5 text-right">{t('repos.colActions')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {jobs.length === 0 ? (
              <tr>
                <td colSpan={8} className="px-6 py-12 text-center" style={{ color: 'var(--text-muted)' }}>
                  {t('jobs.empty')}
                </td>
              </tr>
            ) : (
              jobs.map((job) => {
                const expanded = expandedId === job.id;
                const linkedRepo = job.repoId ? repoMap.get(job.repoId) : undefined;
                const canRetry =
                  job.status === 'failed' || job.status === 'dead_letter' || job.status === 'canceled';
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
                        <span className="inline-flex items-center gap-1.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{ backgroundColor: statusColor(job.status) }}
                          />
                          {statusLabel(job.status)}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        {linkedRepo ? (
                          <Link
                            to={`/repositories/${linkedRepo.id}`}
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
                      <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                        {job.attempts} / {job.maxAttempts}
                      </td>
                      <td className="px-4 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
                        {job.lockedBy || '—'}
                      </td>
                      <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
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

                          {job.lastError && (
                            <div className="mb-3 rounded-md border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400">
                              <div className="mb-0.5 font-medium">{t('jobs.detailError')}</div>
                              <div className="font-mono break-all">{job.lastError}</div>
                            </div>
                          )}

                          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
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
                                {JSON.stringify(job.result ?? {}, null, 2)}
                              </pre>
                            </div>
                          </div>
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
