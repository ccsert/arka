import { Fragment, useMemo, useState, type FormEvent } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  Play,
  RefreshCw,
  RotateCcw,
  XCircle,
} from 'lucide-react';
import {
  cancelJob,
  enqueueJob,
  listJobs,
  listRepositories,
  retryJob,
} from '../client/sdk.gen';
import type { AsyncJob, Repository } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { NumberInput } from '../components/ui/NumberInput';
import { AppSelect } from '../components/ui/Select';
import { AppSwitch } from '../components/ui/Switch';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

type KindFilter = '' | AsyncJob['kind'];
type StatusFilter = '' | AsyncJob['status'];
type EnqueueKind = 'blob_gc' | 'retention_run' | 'metadata_reindex';

const STATUS_DOT: Record<AsyncJob['status'], string> = {
  queued: '#3b82f6',
  running: '#f59e0b',
  succeeded: '#10b981',
  failed: '#f43f5e',
  dead_letter: '#e11d48',
  canceled: '#71717a',
};

export function JobsPage() {
  const { t } = useI18n();
  const qc = useQueryClient();

  const [kindFilter, setKindFilter] = useState<KindFilter>('');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('');
  const [expandedId, setExpandedId] = useState('');

  // Quick dispatch state
  const [dispatchKind, setDispatchKind] = useState<EnqueueKind>('blob_gc');
  const [dispatchRepoId, setDispatchRepoId] = useState('');
  const [dispatchDryRun, setDispatchDryRun] = useState(true);
  const [dispatchLimit, setDispatchLimit] = useState(500);

  const reposQuery = useQuery({
    queryKey: ['repositories'],
    queryFn: async () => unwrap(await listRepositories()),
  });

  const jobsQuery = useQuery({
    queryKey: ['jobs', kindFilter, statusFilter],
    queryFn: async () =>
      unwrap(
        await listJobs({
          query: {
            kind: kindFilter || undefined,
            status: statusFilter || undefined,
            limit: 100,
          },
        }),
      ),
    refetchInterval: (query) => {
      const items = query.state.data?.items ?? [];
      const hasActive = items.some((j) => j.status === 'queued' || j.status === 'running');
      return hasActive ? 3000 : false;
    },
  });

  const enqueueMut = useMutation({
    mutationFn: async () =>
      unwrap(
        await enqueueJob({
          body: {
            kind: dispatchKind,
            repoId: dispatchKind === 'blob_gc' ? undefined : dispatchRepoId || undefined,
            dryRun: dispatchKind === 'metadata_reindex' ? false : dispatchDryRun,
            limit: dispatchKind === 'blob_gc' ? dispatchLimit : undefined,
          },
        }),
      ),
    onSuccess: (created) => {
      setExpandedId(created.id);
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
  });

  const retryMut = useMutation({
    mutationFn: async (id: string) => unwrap(await retryJob({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['jobs'] }),
  });

  const cancelMut = useMutation({
    mutationFn: async (id: string) => unwrap(await cancelJob({ path: { id } })),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['jobs'] }),
  });

  const repoMap = useMemo(() => {
    const map = new Map<string, Repository>();
    for (const r of reposQuery.data?.items ?? []) {
      map.set(r.id, r);
    }
    return map;
  }, [reposQuery.data]);

  const jobs = jobsQuery.data?.items ?? [];
  const hasActive = jobs.some((j) => j.status === 'queued' || j.status === 'running');
  const needsRepo = dispatchKind !== 'blob_gc';

  const handleDispatch = (e: FormEvent) => {
    e.preventDefault();
    if (needsRepo && !dispatchRepoId) return;
    enqueueMut.mutate();
  };

  const kindLabel = (k: AsyncJob['kind']) => t(`jobs.kind.${k}`);
  const statusLabel = (s: AsyncJob['status']) => t(`jobs.status.${s}`);

  return (
    <div>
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
          {hasActive && (
            <span className="inline-flex items-center gap-1.5 text-[11px]" style={{ color: 'var(--text-muted)' }}>
              <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-amber-500" />
              {t('jobs.livePolling')}
            </span>
          )}
          <Button
            size="sm"
            variant="secondary"
            disabled={jobsQuery.isFetching}
            onClick={() => void jobsQuery.refetch()}
          >
            <RefreshCw className={`h-3 w-3 ${jobsQuery.isFetching ? 'animate-spin' : ''}`} />
            {t('common.refresh')}
          </Button>
        </div>
      </div>

      {/* Quick Maintenance Dispatch Bar */}
      <form
        onSubmit={handleDispatch}
        className="border-b px-6 py-4 space-y-3"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div className="text-xs font-medium" style={{ color: 'var(--text-secondary)' }}>
          {t('jobs.enqueueTitle')}
        </div>
        <div className="grid grid-cols-1 items-end gap-3 md:grid-cols-12">
          <AppSelect
            label={t('jobs.fieldKind')}
            value={dispatchKind}
            onValueChange={(v) => {
              if (v === 'blob_gc' || v === 'retention_run' || v === 'metadata_reindex') {
                setDispatchKind(v);
              }
            }}
            options={[
              { value: 'blob_gc', label: t('jobs.kind.blob_gc') },
              { value: 'metadata_reindex', label: t('jobs.kind.metadata_reindex') },
              { value: 'retention_run', label: t('jobs.kind.retention_run') },
            ]}
            className="md:col-span-3"
          />

          {needsRepo ? (
            <AppSelect
              label={t('jobs.fieldRepo')}
              value={dispatchRepoId}
              onValueChange={setDispatchRepoId}
              placeholder={t('jobs.selectRepo')}
              options={(reposQuery.data?.items ?? []).map((r) => ({
                value: r.id,
                label: r.name,
                description: `${r.format} · ${r.type}`,
              }))}
              className="md:col-span-4"
            />
          ) : (
            <NumberInput
              label={t('jobs.fieldLimit')}
              value={dispatchLimit}
              onChange={setDispatchLimit}
              min={10}
              max={5000}
              step={50}
              unit="blobs"
              className="md:col-span-4"
            />
          )}

          <div className="flex h-8 items-center md:col-span-3">
            {dispatchKind !== 'metadata_reindex' && (
              <AppSwitch
                checked={dispatchDryRun}
                onCheckedChange={setDispatchDryRun}
                label={t('jobs.fieldDryRun')}
              />
            )}
          </div>

          <div className="md:col-span-2">
            <Button
              type="submit"
              variant="primary"
              className="w-full"
              disabled={enqueueMut.isPending || (needsRepo && !dispatchRepoId)}
            >
              <Play className="h-3 w-3" />
              {enqueueMut.isPending ? t('jobs.enqueuing') : t('jobs.enqueueBtn')}
            </Button>
          </div>
        </div>

        {enqueueMut.isError && (
          <div className="rounded-md border border-rose-500/30 bg-rose-500/10 px-2.5 py-2 text-xs text-rose-600 dark:text-rose-400">
            {enqueueMut.error.message}
          </div>
        )}
      </form>

      {/* Filter Bar */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-2"
        style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
      >
        <div className="flex flex-wrap items-center gap-1">
          {(
            [
              '',
              'blob_gc',
              'retention_run',
              'metadata_reindex',
              'vulnerability_scan',
              'webhook_delivery',
              'migration_sync',
            ] as KindFilter[]
          ).map((k) => {
            const active = kindFilter === k;
            return (
              <button
                key={k || 'all'}
                type="button"
                onClick={() => setKindFilter(k)}
                className="h-7 cursor-pointer rounded-md px-2.5 text-xs font-medium transition-colors"
                style={{
                  backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                  color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                }}
              >
                {k === '' ? t('jobs.allKinds') : kindLabel(k)}
              </button>
            );
          })}
        </div>

        <div className="flex flex-wrap items-center gap-1">
          {(['', 'queued', 'running', 'succeeded', 'dead_letter', 'failed', 'canceled'] as StatusFilter[]).map((s) => {
            const active = statusFilter === s;
            return (
              <button
                key={s || 'all'}
                type="button"
                onClick={() => setStatusFilter(s)}
                className="inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-md px-2 text-xs font-medium transition-colors"
                style={{
                  backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                  color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                }}
              >
                {s !== '' && (
                  <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: STATUS_DOT[s] }} />
                )}
                <span>{s === '' ? t('jobs.allStatuses') : statusLabel(s)}</span>
              </button>
            );
          })}
        </div>
      </div>

      {/* Full-bleed Jobs Table */}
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
                  {jobsQuery.isLoading ? t('common.loading') : t('jobs.empty')}
                </td>
              </tr>
            ) : (
              jobs.map((job) => {
                const expanded = expandedId === job.id;
                const repo = job.repoId ? repoMap.get(job.repoId) : undefined;
                const canRetry =
                  job.status === 'failed' || job.status === 'dead_letter' || job.status === 'canceled';
                const canCancel = job.status === 'queued' || job.status === 'running';

                return (
                  <Fragment key={job.id}>
                    <tr
                      className="lin-row cursor-pointer"
                      style={{ borderColor: 'var(--border-subtle)' }}
                      onClick={() => setExpandedId(expanded ? '' : job.id)}
                    >
                      <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {expanded ? (
                          <ChevronDown className="h-3.5 w-3.5" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5" />
                        )}
                      </td>
                      <td className="px-2 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                        <div>{kindLabel(job.kind)}</div>
                        <div className="font-mono text-[10px]" style={{ color: 'var(--text-muted)' }}>
                          {job.id.slice(0, 8)}
                        </div>
                      </td>
                      <td className="px-4 py-2.5">
                        <span
                          className="inline-flex items-center gap-1.5 font-medium"
                          style={{ color: 'var(--text-primary)' }}
                        >
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{ backgroundColor: STATUS_DOT[job.status] }}
                          />
                          {statusLabel(job.status)}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        {repo ? (
                          <Link
                            to={`/repositories/${repo.id}`}
                            onClick={(e) => e.stopPropagation()}
                            className="font-medium hover:underline"
                            style={{ color: 'var(--text-primary)' }}
                          >
                            {repo.name}
                          </Link>
                        ) : job.repoId ? (
                          <span className="font-mono" style={{ color: 'var(--text-muted)' }}>
                            {job.repoId.slice(0, 8)}
                          </span>
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>—</span>
                        )}
                      </td>
                      <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-secondary)' }}>
                        {job.attempts} / {job.maxAttempts}
                      </td>
                      <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                        {job.lockedBy || '—'}
                      </td>
                      <td className="tabular-nums px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {formatDate(job.updatedAt)}
                      </td>
                      <td
                        className="px-6 py-2.5 text-right"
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
                              onClick={() => cancelMut.mutate(job.id)}
                            >
                              <XCircle className="h-3 w-3" />
                              {t('jobs.cancel')}
                            </Button>
                          )}
                        </div>
                      </td>
                    </tr>

                    {expanded && (
                      <tr style={{ backgroundColor: 'var(--bg-subtle)' }}>
                        <td colSpan={8} className="px-6 py-4 space-y-3">
                          <div className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                            {t('jobs.detailMeta', {
                              actor: job.createdBy || 'system',
                              runAfter: formatDate(job.runAfter),
                            })}
                          </div>

                          {job.lastError && (
                            <div className="space-y-1">
                              <div className="text-[11px] font-medium text-rose-600 dark:text-rose-400">
                                {t('jobs.detailError')}
                              </div>
                              <pre className="overflow-x-auto rounded-md border border-rose-500/30 bg-rose-500/8 p-2.5 font-mono text-[11px] text-rose-600 dark:text-rose-400">
                                {job.lastError}
                              </pre>
                            </div>
                          )}

                          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                            <div className="space-y-1">
                              <div className="text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                                {t('jobs.detailPayload')}
                              </div>
                              <pre
                                className="overflow-x-auto rounded-md border p-2.5 font-mono text-[11px]"
                                style={{
                                  backgroundColor: 'var(--bg-code)',
                                  borderColor: 'var(--border-subtle)',
                                  color: 'var(--text-code)',
                                }}
                              >
                                {formatJSON(job.payload)}
                              </pre>
                            </div>
                            <div className="space-y-1">
                              <div className="text-[11px] font-medium" style={{ color: 'var(--text-secondary)' }}>
                                {t('jobs.detailResult')}
                              </div>
                              <pre
                                className="overflow-x-auto rounded-md border p-2.5 font-mono text-[11px]"
                                style={{
                                  backgroundColor: 'var(--bg-code)',
                                  borderColor: 'var(--border-subtle)',
                                  color: 'var(--text-code)',
                                }}
                              >
                                {formatJSON(job.result)}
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
    </div>
  );
}

function formatJSON(value: unknown): string {
  if (value === undefined || value === null) return '{}';
  try {
    return JSON.stringify(value, null, 2);
  } catch {
    return String(value);
  }
}
