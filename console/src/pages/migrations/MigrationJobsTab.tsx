import { useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ArrowLeftRight, RotateCcw, Search, ShieldCheck } from 'lucide-react';
import { resumeMigrationJob } from '../../client/sdk.gen';
import type { MigrationJob, Repository } from '../../client/types.gen';
import {
  MigrationCutoverWorkbench,
  type WorkbenchView,
} from '../../components/MigrationCutoverWorkbench';
import { Button } from '../../components/ui/Button';
import { EmptyState } from '../../components/ui/EmptyState';
import { TextInput } from '../../components/ui/Input';
import { SegmentedControl } from '../../components/ui/SegmentedControl';
import { StatusBadge, type StatusTone } from '../../components/ui/StatusBadge';
import { useToast } from '../../components/ui/Toast';
import { formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

export function classifyMigrationFailure(job: Pick<MigrationJob, 'status' | 'failedCount' | 'lastError'>) {
  if (job.status !== 'failed') return null;
  if (job.lastError?.startsWith('reindex target repository:')) return job.failedCount > 0 ? 'items-and-index' : 'index';
  return job.failedCount > 0 ? 'items' : 'task';
}

function formatElapsed(startedAt?: string | null, completedAt?: string | null): string {
  if (!startedAt) return '';
  const startMs = Date.parse(startedAt);
  if (Number.isNaN(startMs)) return '';
  const endMs = completedAt ? Date.parse(completedAt) : Date.now();
  if (Number.isNaN(endMs) || endMs < startMs) return '';
  const totalSec = Math.floor((endMs - startMs) / 1000);
  if (totalSec < 60) return `${totalSec}s`;
  const totalMin = Math.floor(totalSec / 60);
  if (totalMin < 60) return `${totalMin}m ${totalSec % 60}s`;
  const hours = Math.floor(totalMin / 60);
  return `${hours}h ${totalMin % 60}m`;
}

type StatusFilter = 'all' | 'running' | 'pending' | 'failed' | 'completed';

export function MigrationJobsTab({
  jobs, hostedRepos, selectedJob, selectedJobId, pollingJobId, workbenchView, workbenchSourceWide,
  setWorkbenchView, setWorkbenchSourceWide, selectJobForWorkbench, handleJobAccepted,
}: {
  jobs: MigrationJob[];
  hostedRepos: Repository[];
  selectedJob: MigrationJob | null;
  selectedJobId: string;
  pollingJobId: string;
  workbenchView: WorkbenchView;
  workbenchSourceWide: boolean;
  setWorkbenchView: (view: WorkbenchView) => void;
  setWorkbenchSourceWide: (sourceWide: boolean) => void;
  selectJobForWorkbench: (jobId: string) => void;
  handleJobAccepted: (job: MigrationJob) => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const [search, setSearch] = useState('');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');

  const resumeJobMut = useMutation({
    mutationFn: async (jobId: string) => unwrap(await resumeMigrationJob({ path: { id: jobId } })),
    onSuccess: () => {
      toast.success(t('toast.jobRetried'));
      void qc.invalidateQueries({ queryKey: ['migrations', 'jobs'] });
    },
    onError: (err) => toast.apiError(err),
  });

  const hostedRepoById = useMemo(
    () => new Map(hostedRepos.map((r) => [r.id, r])),
    [hostedRepos],
  );

  const counts = useMemo(() => {
    const c = { all: jobs.length, running: 0, pending: 0, failed: 0, completed: 0 };
    let totalBytes = 0;
    for (const j of jobs) {
      totalBytes += j.bytesTransferred;
      if (j.status === 'running') c.running++;
      else if (j.status === 'pending') c.pending++;
      else if (j.status === 'failed' || j.status === 'canceled') c.failed++;
      else if (j.status === 'completed') c.completed++;
    }
    return { ...c, totalBytes };
  }, [jobs]);

  const filteredJobs = useMemo(() => {
    const q = search.trim().toLowerCase();
    return jobs.filter((j) => {
      if (statusFilter === 'running' && j.status !== 'running') return false;
      if (statusFilter === 'pending' && j.status !== 'pending') return false;
      if (statusFilter === 'failed' && j.status !== 'failed' && j.status !== 'canceled') return false;
      if (statusFilter === 'completed' && j.status !== 'completed') return false;
      if (!q) return true;
      const targetName = hostedRepoById.get(j.targetRepoId)?.name ?? '';
      return (
        j.sourceRepoName.toLowerCase().includes(q) ||
        targetName.toLowerCase().includes(q) ||
        j.id.toLowerCase().includes(q)
      );
    });
  }, [jobs, statusFilter, search, hostedRepoById]);

  const jobStatusMeta = (status: MigrationJob['status']): { tone: StatusTone; label: string } => {
    switch (status) {
      case 'completed':
        return { tone: 'success', label: t('mig.status.completed') };
      case 'running':
        return { tone: 'warning', label: t('mig.status.running') };
      case 'pending':
        return { tone: 'info', label: t('mig.status.pending') };
      case 'failed':
        return { tone: 'danger', label: t('mig.status.failed') };
      case 'canceled':
      default:
        return { tone: 'neutral', label: t('mig.status.canceled') };
    }
  };

  return (
    <Tabs.Content value="jobs">
      {jobs.length > 0 && (
        <div
          className="flex flex-wrap items-center justify-between gap-2.5 border-b px-6 py-2.5"
          style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
        >
          <div className="flex flex-wrap items-center gap-2">
            <TextInput
              value={search}
              onChange={setSearch}
              clearable
              placeholder={t('mig.filterPlaceholder')}
              leftIcon={<Search className="h-3.5 w-3.5" />}
              className="w-60"
            />
            <SegmentedControl<StatusFilter>
              value={statusFilter}
              onChange={setStatusFilter}
              options={[
                { value: 'all', label: `${t('mig.filterAll')} (${counts.all})` },
                { value: 'running', label: `${t('mig.status.running')} (${counts.running})` },
                { value: 'pending', label: `${t('mig.status.pending')} (${counts.pending})` },
                { value: 'failed', label: `${t('mig.status.failed')} (${counts.failed})` },
                { value: 'completed', label: `${t('mig.status.completed')} (${counts.completed})` },
              ]}
            />
          </div>
          <div className="flex items-center gap-3 text-xs tabular-nums" style={{ color: 'var(--text-muted)' }}>
            {counts.running > 0 && (
              <span style={{ color: 'var(--status-warning-text)' }}>
                {t('mig.runningCount', { count: counts.running })}
              </span>
            )}
            <span>{t('mig.transferredSummary', { bytes: formatBytes(counts.totalBytes) })}</span>
          </div>
        </div>
      )}

      <div
        className={`lin-records overflow-x-auto ${selectedJob ? 'max-h-[420px] overflow-y-auto' : ''}`}
      >
        <table className="w-full text-left text-[13px]">
          <thead
            className="sticky top-0 z-10 border-b text-[11px] font-medium uppercase tracking-wider"
            style={{
              backgroundColor: 'var(--bg-surface)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-muted)',
            }}
          >
            <tr>
              <th className="whitespace-nowrap px-6 py-2.5">{t('mig.colSourceRepo')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colTargetRepoJob')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colStatus')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colProgress')}</th>
              <th className="whitespace-nowrap px-4 py-2.5 text-right">{t('mig.colTransferred')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colStarted')}</th>
              <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {filteredJobs.length === 0 ? (
              <tr>
                <td colSpan={7}>
                  <EmptyState icon={<ArrowLeftRight className="h-4 w-4" />} title={t('mig.noJobs')} />
                </td>
              </tr>
            ) : (
              filteredJobs.map((j) => {
                const meta = jobStatusMeta(j.status);
                const failurePhase = classifyMigrationFailure(j);
                const processed = j.importedCount + j.skippedCount + j.failedCount;
                const rawPct =
                  j.totalDiscovered > 0
                    ? Math.min(100, Math.round((processed / j.totalDiscovered) * 100))
                    : j.status === 'completed'
                      ? 100
                      : 0;
                const streamingFull = j.status === 'running' && j.totalDiscovered > 0 && processed >= j.totalDiscovered;
                const pct = streamingFull ? 92 : rawPct;
                const isSelected = selectedJobId === j.id;
                const targetRepo = hostedRepoById.get(j.targetRepoId);
                const elapsed = formatElapsed(j.startedAt, j.completedAt);
                return (
                  <tr
                    key={j.id}
                    className="lin-row cursor-pointer"
                    onClick={() => selectJobForWorkbench(j.id)}
                    style={{
                      borderColor: 'var(--border-subtle)',
                      backgroundColor: isSelected ? 'var(--bg-active)' : undefined,
                    }}
                  >
                    <td className="px-6 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                      <div className="flex items-center gap-2">
                        <span>{j.sourceRepoName}</span>
                        {j.dryRun && (
                          <span
                            className="rounded border px-1 py-0.25 font-mono text-[10px]"
                            style={{
                              borderColor: 'var(--border-subtle)',
                              backgroundColor: 'var(--bg-subtle)',
                              color: 'var(--text-muted)',
                            }}
                          >
                            dry-run
                          </span>
                        )}
                      </div>
                    </td>
                    <td data-label={t('mig.colTargetRepoJob')} className="whitespace-nowrap px-4 py-2.5 font-mono text-xs" style={{ color: 'var(--text-secondary)' }}>
                      {targetRepo?.name ?? (j.targetRepoId.length <= 16 ? j.targetRepoId : j.targetRepoId.slice(0, 8))}
                    </td>
                    <td data-label={t('mig.colStatus')} className="whitespace-nowrap px-4 py-2.5">
                      <StatusBadge tone={meta.tone} variant="dot" pulse={j.status === 'running' || pollingJobId === j.id}>
                        {meta.label}
                      </StatusBadge>
                      {failurePhase && (
                        <p className="mt-1 whitespace-normal text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                          {t(failurePhase === 'index' ? 'mig.failureIndex' : failurePhase === 'items-and-index' ? 'mig.failureItemsAndIndex' : failurePhase === 'items' ? 'mig.failureItems' : 'mig.failureTask')}
                        </p>
                      )}
                    </td>
                    <td data-label={t('mig.colProgress')} className="min-w-[230px] px-4 py-2.5">
                      <div className="space-y-1">
                        <div
                          className="h-1.5 w-full max-w-[230px] overflow-hidden rounded-full"
                          style={{ backgroundColor: 'var(--bg-active)' }}
                        >
                          <div
                            className={`h-full rounded-full transition-all ${streamingFull ? 'motion-safe:animate-pulse' : ''}`}
                            style={{
                              width: `${pct}%`,
                              backgroundColor:
                                j.failedCount > 0
                                  ? 'var(--status-danger-base)'
                                  : j.status === 'completed'
                                    ? 'var(--status-success-base)'
                                    : 'var(--accent)',
                            }}
                          />
                        </div>
                        <div className="tabular-nums text-[11px]" style={{ color: 'var(--text-muted)' }}>
                          {t('mig.progressDetail', {
                            imported: j.importedCount.toLocaleString(),
                            skipped: j.skippedCount.toLocaleString(),
                            failed: j.failedCount.toLocaleString(),
                            total: j.totalDiscovered.toLocaleString(),
                          })}
                          {streamingFull && (
                            <span className="ml-1.5 whitespace-nowrap" style={{ color: 'var(--status-warning-text)' }}>
                              · {t('mig.progressScanning')}
                            </span>
                          )}
                        </div>
                      </div>
                    </td>
                    <td data-label={t('mig.colTransferred')} className="tabular-nums whitespace-nowrap px-4 py-2.5 text-right text-xs" style={{ color: 'var(--text-secondary)' }}>
                      {formatBytes(j.bytesTransferred)}
                    </td>
                    <td data-label={t('mig.colStarted')} className="tabular-nums whitespace-nowrap px-4 py-2.5 text-xs" style={{ color: 'var(--text-muted)' }}>
                      <div>{formatDate(j.startedAt)}</div>
                      {elapsed && (
                        <div className="text-[11px] opacity-80">
                          {t('mig.jobElapsed', { duration: elapsed })}
                        </div>
                      )}
                    </td>
                    <td
                      className="whitespace-nowrap px-6 py-2.5 text-right"
                      onClick={(e) => e.stopPropagation()}
                    >
                      <div className="inline-flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant={isSelected ? 'secondary' : 'ghost'}
                          onClick={() => selectJobForWorkbench(j.id)}
                          style={isSelected ? { borderColor: 'var(--accent)', color: 'var(--accent-text)' } : undefined}
                        >
                          <ShieldCheck className="h-3 w-3" />
                          {isSelected ? t('mig.inspectActive') : t('mig.viewJobBtn')}
                        </Button>
                        {(j.status === 'failed' || j.status === 'canceled') && (
                          <Button size="sm" variant="secondary" onClick={() => resumeJobMut.mutate(j.id)}>
                            <RotateCcw className="h-3 w-3" /> {t('mig.resume')}
                          </Button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

      {selectedJob ? (
        <MigrationCutoverWorkbench
          job={selectedJob}
          targetRepoName={hostedRepoById.get(selectedJob.targetRepoId)?.name}
          polling={Boolean(pollingJobId && pollingJobId === selectedJob.id)}
          initialView={workbenchView}
          initialSourceWide={workbenchSourceWide}
          onViewChange={(nextView) => {
            setWorkbenchView(nextView);
            const next = new URLSearchParams(searchParams);
            if (nextView === 'reconciliation') next.set('view', 'reconciliation');
            else next.delete('view');
            setSearchParams(next, { replace: true });
          }}
          onSourceWideChange={(nextWide) => {
            setWorkbenchSourceWide(nextWide);
            const next = new URLSearchParams(searchParams);
            if (nextWide) next.set('sourceWide', 'true');
            else next.delete('sourceWide');
            setSearchParams(next, { replace: true });
          }}
          onJobAccepted={handleJobAccepted}
        />
      ) : jobs.length > 0 ? (
        <div
          className="border-t px-6 py-8 text-center text-xs"
          style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
        >
          {t('mig.workbenchSelectPrompt')}
        </div>
      ) : null}
    </Tabs.Content>
  );
}
