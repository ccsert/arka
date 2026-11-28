import { useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';
import * as Tabs from '@radix-ui/react-tabs';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { ArrowLeftRight, RotateCcw, ShieldCheck } from 'lucide-react';
import { resumeMigrationJob } from '../../client/sdk.gen';
import type { MigrationJob, Repository } from '../../client/types.gen';
import {
  MigrationCutoverWorkbench,
  type WorkbenchView,
} from '../../components/MigrationCutoverWorkbench';
import { Button } from '../../components/ui/Button';
import { EmptyState } from '../../components/ui/EmptyState';
import { StatusBadge, type StatusTone } from '../../components/ui/StatusBadge';
import { useToast } from '../../components/ui/Toast';
import { formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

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
      <div className="overflow-x-auto">
        <table className="w-full text-left text-xs">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="whitespace-nowrap px-6 py-2.5">{t('mig.colSourceRepo')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colTargetRepoJob')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colStatus')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colProgress')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colTransferred')}</th>
              <th className="whitespace-nowrap px-4 py-2.5">{t('mig.colStarted')}</th>
              <th className="whitespace-nowrap px-6 py-2.5 text-right">{t('repos.colActions')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {jobs.length === 0 ? (
              <tr>
                <td colSpan={7}>
                  <EmptyState icon={<ArrowLeftRight className="h-4 w-4" />} title={t('mig.noJobs')} />
                </td>
              </tr>
            ) : (
              jobs.map((j) => {
                const meta = jobStatusMeta(j.status);
                const processed = j.importedCount + j.skippedCount + j.failedCount;
                const pct =
                  j.totalDiscovered > 0
                    ? Math.min(100, Math.round((processed / j.totalDiscovered) * 100))
                    : j.status === 'completed'
                      ? 100
                      : 0;
                const isSelected = selectedJobId === j.id;
                const targetRepo = hostedRepoById.get(j.targetRepoId);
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
                    <td className="whitespace-nowrap px-4 py-2.5 font-mono text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                      {targetRepo?.name ?? j.targetRepoId.slice(0, 8)}
                    </td>
                    <td className="whitespace-nowrap px-4 py-2.5">
                      <StatusBadge tone={meta.tone} variant="dot" pulse={j.status === 'running' || pollingJobId === j.id}>
                        {meta.label}
                      </StatusBadge>
                    </td>
                    <td className="min-w-[210px] px-4 py-2.5">
                      <div className="space-y-1">
                        <div
                          className="h-1.5 w-full max-w-[220px] overflow-hidden rounded-full"
                          style={{ backgroundColor: 'var(--bg-active)' }}
                        >
                          <div
                            className="h-full rounded-full transition-all"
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
                            imported: j.importedCount,
                            skipped: j.skippedCount,
                            failed: j.failedCount,
                            total: j.totalDiscovered,
                          })}
                        </div>
                      </div>
                    </td>
                    <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {formatBytes(j.bytesTransferred)}
                    </td>
                    <td className="tabular-nums whitespace-nowrap px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                      {formatDate(j.startedAt)}
                    </td>
                    <td
                      className="whitespace-nowrap px-6 py-2.5 text-right"
                      onClick={(e) => e.stopPropagation()}
                    >
                      <div className="inline-flex items-center gap-1.5">
                        <Button
                          size="sm"
                          variant={isSelected ? 'primary' : 'secondary'}
                          onClick={() => selectJobForWorkbench(j.id)}
                        >
                          <ShieldCheck className="h-3 w-3" />
                          {isSelected ? t('mig.inspectActive') : t('mig.inspectBtn')}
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
