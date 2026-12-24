import { useState } from 'react';
import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { CheckCircle2, LoaderCircle, ScanSearch, Trash2 } from 'lucide-react';
import { enqueueJob, getJob } from '../../client/sdk.gen';
import type { AsyncJob, BlobGcResult } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ConfirmDialog } from '../../components/ui/ConfirmDialog';
import { ErrorState } from '../../components/ui/ErrorState';
import { NumberInput } from '../../components/ui/NumberInput';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

type Ticket = { id: string; limit: number; dryRun: boolean };
function remember(key: string): Ticket | null {
  try {
    const saved: unknown = JSON.parse(sessionStorage.getItem(key) ?? 'null');
    if (saved && typeof saved === 'object' && 'id' in saved && typeof saved.id === 'string' && /^[a-f0-9-]{36}$/.test(saved.id)
      && 'limit' in saved && typeof saved.limit === 'number' && Number.isInteger(saved.limit) && saved.limit > 0 && saved.limit <= 2000
      && 'dryRun' in saved && typeof saved.dryRun === 'boolean') return { id: saved.id, limit: saved.limit, dryRun: saved.dryRun };
  } catch { /* Storage can be unavailable. Keep tracking in the query cache. */ }
  return null;
}

function gcReceipt(job: AsyncJob | undefined, ticket: Ticket | null): BlobGcResult | undefined {
  const result = job?.result;
  if (!ticket || job?.id !== ticket.id || job.kind !== 'blob_gc' || job.status !== 'succeeded'
    || !result || typeof result !== 'object' || !('dryRun' in result) || result.dryRun !== ticket.dryRun
    || !('deletedBlobs' in result) || !('orphanedBlobs' in result) || !('reclaimedBytes' in result)) return;
  const { dryRun, deletedBlobs, orphanedBlobs, reclaimedBytes } = result;
  if (typeof deletedBlobs === 'number' && typeof orphanedBlobs === 'number' && typeof reclaimedBytes === 'number')
    return { dryRun, deletedBlobs, orphanedBlobs, reclaimedBytes };
}
const active = (job?: AsyncJob) => job?.status === 'queued' || job?.status === 'running';

export function StorageMaintenance({ account }: { account: string }) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const storage = 'arka.gc.' + account;
  const key = ['storage-maintenance', account];
  const ticket = useQuery({ queryKey: key, queryFn: () => remember(storage), initialData: () => remember(storage), staleTime: Infinity }).data;
  const [limit, setLimit] = useState(ticket?.limit ?? 500);
  const [confirm, setConfirm] = useState(false);
  const submit = useMutation({
    mutationKey: key,
    mutationFn: async (dryRun: boolean) => unwrap(await enqueueJob({ body: { kind: 'blob_gc', dryRun, limit, maxAttempts: 1 } })),
    onSuccess: (job, dryRun) => {
      const next: Ticket = { id: job.id, limit, dryRun };
      try { sessionStorage.setItem(storage, JSON.stringify(next)); } catch { /* query cache still holds the job */ }
      qc.setQueryData(key, next);
      qc.setQueryData(['gc-job', account, job.id], job);
      void qc.invalidateQueries({ queryKey: ['jobs'] });
      setConfirm(false);
    },
    onError: () => setConfirm(false),
  });
  const posting = useIsMutating({ mutationKey: key }) > 0;
  const query = useQuery({
    queryKey: ['gc-job', account, ticket?.id], enabled: !!ticket, retry: 1,
    queryFn: async ({ signal }) => unwrap(await getJob({ path: { id: ticket!.id }, signal })),
    refetchInterval: (q) => active(q.state.data) && !q.state.error ? 1500 : false,
  });
  const job = query.data;
  const busy = posting || (!!ticket && !query.isError && (query.isPending || active(job)));
  const result = gcReceipt(job, ticket);
  const sameLimit = limit === ticket?.limit;
  const canReclaim = !busy && !query.isError && !submit.isError && sameLimit && !!result?.dryRun && result.orphanedBlobs > 0;
  const scanning = busy && (posting ? submit.variables : ticket?.dryRun);
  const running = scanning ? t('gc.scanning') : t('gc.reclaiming');
  return <div className="max-w-4xl space-y-5 px-4 py-5 md:px-6">
    <p className="text-xs leading-5 text-[var(--text-secondary)]">{t('platform.gcHint')}</p>
    <div className="flex flex-wrap items-end gap-2">
      <NumberInput label={t('platform.gcBatchLimit')} value={limit} onChange={setLimit} min={1} max={2000} disabled={busy} step={100} className="w-40" />
      <Button className="h-9" disabled={busy} onClick={() => submit.mutate(true)}>
        {scanning ? <LoaderCircle className="size-4 motion-safe:animate-spin" /> : <ScanSearch size={15} />}
        {scanning ? t('gc.scanning') : t('platform.gcDryRun')}
      </Button>
      <Button className="h-9" variant="danger" disabled={!canReclaim} onClick={() => setConfirm(true)}>
        <Trash2 size={14} />{t('platform.gcRun')}
      </Button>
    </div>
    <section role="status" aria-live="polite" className="space-y-3 rounded-lg border border-[var(--border-subtle)] p-4 text-xs">
      {busy ? <div className="flex items-center gap-2 font-medium">
        <LoaderCircle className="size-4 motion-safe:animate-spin text-[var(--accent-text)]" />
        {posting ? t('gc.submitting') : running}
        {!posting && job && <StatusBadge tone="info">{t(`jobs.status.${job.status}`)}</StatusBadge>}
      </div> : submit.isError ? <ErrorState compact error={submit.error} />
        : query.isError ? <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />
        : result ? <>
          <div className="flex items-center gap-2 font-medium">
            <CheckCircle2 className="size-4 text-[var(--status-success-text)]" />
            {t(result.dryRun ? 'gc.scanned' : 'toast.gcDone')}
          </div>
          <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3">
            {[[t('gc.candidates'), result.orphanedBlobs], [t(result.dryRun ? 'gc.estimate' : 'gc.released'), formatBytes(result.reclaimedBytes)],
              [t('gc.removed'), result.deletedBlobs]].map(([label, value]) => <div key={label}>
              <dt className="text-[var(--text-muted)]">{label}</dt>
              <dd className="mt-1 text-base font-semibold tabular-nums">{value}</dd>
            </div>)}
          </dl>
        </> : job ? <p role="alert" className="break-words text-[var(--status-danger-text)]">
          {t(`jobs.status.${job.status}`)} · {job.lastError || t('gc.noResult')}
        </p> : <p>{t('gc.start')}</p>}
      {busy && <p className="text-[var(--text-secondary)]">{t('gc.background')}</p>}
      {!busy && !submit.isError && !query.isError && result && <p className="text-[var(--text-secondary)]">
        {t(!sameLimit ? 'gc.changed' : !result.dryRun ? 'gc.rescan' : result.orphanedBlobs ? 'gc.review' : 'gc.empty')}
      </p>}
      {ticket && !posting && !submit.isError && <div className="flex flex-wrap items-center gap-2 border-t border-[var(--border-subtle)] pt-3 text-[var(--text-muted)]">
        <span>{t('gc.batch', { count: ticket.limit })}</span>
        {job && <time>{formatDate(job.completedAt || job.createdAt)}</time>}
        <code title={ticket.id}>{ticket.id.slice(0, 8)}</code>
        <Link className="ml-auto text-[var(--accent-text)] hover:underline" to={'/jobs?kind=blob_gc&job=' + ticket.id}>{t('platform.openJobs')}</Link>
      </div>}
    </section>
    <ConfirmDialog open={confirm} onOpenChange={setConfirm} title={t('confirm.runBlobGcTitle')}
      description={t('confirm.runBlobGcDesc')} impact={t('gc.confirm', { count: result?.orphanedBlobs ?? 0, bytes: formatBytes(result?.reclaimedBytes ?? 0), limit })}
      confirmCheckboxLabel={t('confirm.irreversibleAck')} confirmLabel={t('platform.gcRun')}
      loading={posting} confirmDisabled={!canReclaim} onConfirm={() => { if (canReclaim) submit.mutate(false); }} />
  </div>;
}
