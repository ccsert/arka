import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { cancelJob, getJob, retryJob } from '../client/sdk.gen';
import type { BindingImpactJob, Repository, RetentionDefinition } from '../client/types.gen';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { BindingImpact } from './BindingImpact';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { Modal } from './ui/Modal';
import { useToast } from './ui/Toast';

export function ImpactJobDialog({ id, definitions, repos, resume, close }: {
  id: string; definitions: RetentionDefinition[]; repos: Repository[];
  resume: (analysis: BindingImpactJob, analyzedAt?: string) => (() => void) | undefined; close: () => void;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const key = ['jobs', id, 'binding-impact'];
  const query = useQuery({
    queryKey: key,
    queryFn: async ({ signal }) => unwrap(await getJob({ path: { id }, signal })),
    refetchInterval: ({ state }) => ['queued', 'running'].includes(state.data?.status ?? '') ? 1500 : false,
    staleTime: 0,
  });
  const change = useMutation({
    mutationFn: async (cancel: boolean) => unwrap(await (cancel ? cancelJob : retryJob)({ path: { id } })),
    onSuccess: (updated) => qc.setQueryData(key, updated),
    onError: (err) => toast.apiError(err),
    onSettled: () => { void qc.invalidateQueries({ queryKey: ['jobs'] }); },
  });
  const job = query.data;
  const batch = job?.bindingImpact;
  const target = definitions.find((d) => d.id === batch?.definitionId);
  const source = definitions.find((d) => d.id === batch?.change.previousId);
  const pending = job?.status === 'queued' || job?.status === 'running';
  const review = batch?.report && resume(batch, job?.completedAt);
  return <Modal open size="xl" title={t('jobs.kind.retention_impact')} description={t('impact.backgroundHint')}
    onOpenChange={(open) => { if (!open) close(); }}>
    {query.isError ? <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />
      : !job ? <p className="text-xs">{t('common.loading')}</p>
      : !batch ? <p className="text-xs">{t('impact.unavailable')}</p>
      : <div className="space-y-3 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="break-all text-sm font-medium">
            {target ? <>{target.name} {source ? <>v{source.version} → </> : <>{t(batch.change.action === 'detach' ? 'library.detach' : 'library.attach')} · </>}v{target.version}</> : batch.definitionId}
          </span>
          <span className="tabular-nums">{t(`jobs.status.${job.status}`)} · {batch.completed}/{batch.change.repoIds?.length}</span>
        </div>
        <p className="text-[var(--text-muted)]">{formatDate(job.completedAt ?? job.createdAt)} · {job.createdBy}</p>
        {job.lastError && <p className="break-words text-[var(--status-danger-text)]">{job.lastError}</p>}
        {batch.report?.items && <BindingImpact rows={batch.report.items} repos={repos} />}
        {batch.report && !review && <p className="text-[var(--status-warning-text)]">{t('impact.stale')}</p>}
        <div className="flex flex-wrap justify-end gap-2">
          {pending && <Button size="sm" variant="secondary" disabled={change.isPending} onClick={() => change.mutate(true)}>{t('impact.cancel')}</Button>}
          <Button size="sm" variant="secondary" onClick={close}>{t('impact.back')}</Button>
          {!pending && job.status !== 'succeeded' && !job.acknowledgedAt &&
            <Button size="sm" disabled={change.isPending} onClick={() => change.mutate(false)}>{t('jobs.retry')}</Button>}
          {review && <Button size="sm" onClick={review}>{t('impact.review')}</Button>}
        </div>
      </div>}
  </Modal>;
}
