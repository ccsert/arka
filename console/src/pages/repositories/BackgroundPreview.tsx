import { useEffect, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Download, LoaderCircle, ListChecks } from 'lucide-react';
import { cancelJob, enqueueJob, getJob, listRetentionPreviewItems } from '../../client/sdk.gen';
import type { AsyncJob, RetentionPreview } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { CopyButton } from '../../components/ui/CopyButton';
import { ErrorState } from '../../components/ui/ErrorState';
import { Modal } from '../../components/ui/Modal';
import { StatusBadge } from '../../components/ui/StatusBadge';
import { useToast } from '../../components/ui/Toast';
import { ApiError, formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

const muted = 'text-xs leading-5 text-[var(--text-secondary)]';
const pageSize = 20;
const pending = (job?: AsyncJob) => job?.status === 'running' || job?.status === 'queued';

function PreviewRows({ jobId, preview }: { jobId: string; preview: RetentionPreview }) {
  const { t } = useI18n();
  const toast = useToast();
  const [offset, go] = useState(0);
  const [exported, setExported] = useState(0);
  const stop = useRef<AbortController | null>(null);
  useEffect(() => () => stop.current?.abort(), []);
  const total = preview.candidateCount;
  const query = useQuery({
    queryKey: ['jobs', jobId, 'retention-preview', offset],
    queryFn: async ({ signal }) => unwrap(await listRetentionPreviewItems({
      path: { id: jobId }, query: { limit: pageSize, offset }, signal,
    })),
    retry: false,
  });

  const download = useMutation({
    mutationFn: async () => {
      const controller = new AbortController();
      stop.current = controller;
      setExported(0);
      const parts: Blob[] = [];
      let next = 0;
      while (next < total) {
        const page = unwrap(await listRetentionPreviewItems({
          path: { id: jobId }, query: { limit: 500, offset: next }, signal: controller.signal,
        }));
        const rows = page.items ?? [];
        if (page.total !== total || rows.length !== Math.min(500, total - next)) throw new Error(t('background.incomplete'));
        parts.push(new Blob([rows.map((row) => JSON.stringify(row) + '\n').join('')]));
        next += rows.length;
        setExported(next);
      }
      if (controller.signal.aborted) return;
      const url = URL.createObjectURL(new Blob(parts, { type: 'application/x-ndjson' }));
      const anchor = document.createElement('a');
      anchor.href = url;
      anchor.download = `retention-${jobId}.jsonl`;
      anchor.click();
      window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
    },
    onError: (error) => { if (!stop.current?.signal.aborted) toast.apiError(error); },
    onSettled: () => { stop.current = null; },
  });

  if (query.isError) return query.error instanceof ApiError && query.error.status === 404
    ? <p role="alert" className={muted}>{t('background.expired')}</p>
    : <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />;
  const rows = query.data?.items ?? [];
  return <div className="space-y-2">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <span className="text-xs font-medium">{t('background.candidates', { count: total.toLocaleString() })}</span>
      {download.isPending ? <Button size="sm" variant="secondary" onClick={() => stop.current?.abort()}>
        {t('background.cancelExport', { count: exported, total })}
      </Button> : <Button size="sm" variant="secondary" disabled={!query.isSuccess} onClick={() => download.mutate()}>
        <Download className="size-3.5" />{t('background.export')}
      </Button>}
    </div>
    <div className="max-h-72 overflow-auto rounded-md border border-[var(--border-subtle)]">
      <table className="w-full text-left text-xs">
        <thead className="sticky top-0 bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
          <tr>
            <th className="px-3 py-2 font-medium">{t('background.path')}</th>
            <th className="px-3 py-2 font-medium">{t('background.reason')}</th>
            <th className="whitespace-nowrap px-3 py-2 text-right font-medium">{t('background.size')}</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-[var(--border-subtle)]">
          {query.isPending && <tr><td colSpan={3} className="p-6 text-center">{t('common.loading')}</td></tr>}
          {rows.map((row) => <tr className="lin-row" key={row.path}>
            <td className="min-w-32 break-all px-3 py-2 font-mono">{row.path}</td>
            <td className="min-w-24 break-words px-3 py-2 text-[var(--text-secondary)]">
              {row.derived ? t('retention.derivedReason') : row.policies?.length
                ? t('library.selected', { names: row.policies.join(' · ') })
                : t('retention.matchingGroups', { groups: row.ruleGroups?.join(', ') ?? '' })}
            </td>
            <td className="whitespace-nowrap px-3 py-2 text-right tabular-nums">{formatBytes(row.sizeBytes)}</td>
          </tr>)}
        </tbody>
      </table>
    </div>
    <div className="flex flex-wrap items-center justify-between gap-2">
      <CopyButton value={`arkactl jobs export-preview ${jobId}`} label={t('background.copyCommand')} />
      <div className="flex items-center gap-2 text-xs tabular-nums">
        <Button size="sm" variant="secondary" disabled={query.isPending || !offset} onClick={() => go(offset - pageSize)}>{t('search.prev')}</Button>
        {offset + 1}–{Math.min(total, offset + pageSize)} / {total}
        <Button size="sm" variant="secondary" disabled={query.isPending || offset + pageSize >= total} onClick={() => go(offset + pageSize)}>{t('search.next')}</Button>
      </div>
    </div>
  </div>;
}

function PreviewStatus({ id, repoId, revision }: { id: string; repoId: string; revision?: string }) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const key = ['jobs', id, 'preview-status'];
  const query = useQuery({
    queryKey: key, queryFn: async ({ signal }) => unwrap(await getJob({ path: { id }, signal })),
    refetchInterval: (q) => pending(q.state.data) ? 1500 : false,
    retry: false,
  });
  const cancel = useMutation({
    mutationFn: async () => unwrap(await cancelJob({ path: { id } })),
    onSuccess: (job) => {
      qc.setQueryData(key, job);
      void qc.invalidateQueries({ queryKey: ['jobs'] });
    },
    onError: (error) => { toast.apiError(error); void query.refetch(); },
  });
  if (query.isError) return <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />;
  const job = query.data;
  if (!job) return <p className={muted}>{t('common.loading')}</p>;
  if (job.repoId !== repoId || job.kind !== 'retention_run' || !job.payload ||
    typeof job.payload !== 'object' || !('dryRun' in job.payload) || job.payload.dryRun !== true) {
    return <p role="alert" className={muted}>{t('background.wrongJob')}</p>;
  }
  const p = job.retentionPreview;
  const running = pending(job);
  const done = job.status === 'succeeded';
  return <div className="space-y-3">
    <div className="flex flex-wrap items-center gap-2">
      <StatusBadge tone={done ? 'success' : running ? 'info' : 'warning'}>
        {running && <LoaderCircle className="size-3 motion-safe:animate-spin" />}{t(`jobs.status.${job.status}`)}
      </StatusBadge>
      <code className="break-all text-[11px] text-[var(--text-secondary)]">{id}</code>
      <CopyButton value={`${window.location.origin}/repositories/${repoId}?tab=retention&previewJob=${id}`} label={t('background.copyLink')} />
      {running && <Button className="ml-auto" size="sm" variant="secondary" disabled={cancel.isPending} onClick={() => cancel.mutate()}>
        {t('background.cancel')}
      </Button>}
    </div>
    {running && <p role="status" className={muted}>{p ? t(`background.${p.stage}`) : t('background.wait')}</p>}
    {job.lastError && <p role="alert" className="break-all text-xs text-[var(--status-danger-text)]">{job.lastError}</p>}
    {p && <>
      <div className="grid grid-cols-2 gap-y-3 border-y border-[var(--border-subtle)] py-3 sm:grid-cols-4">
        {([
          ['background.scanned', p.scanned.toLocaleString()], ['background.evaluated', p.evaluatedCount.toLocaleString()],
          ['background.selected', p.candidateCount.toLocaleString()], ['background.logical', formatBytes(p.logicalBytes)],
        ] as const).map(([label, value]) => <div key={label}>
          <div className={muted}>{t(label)}</div><span className="text-lg font-semibold tabular-nums">{value}</span>
        </div>)}
      </div>
      <div className={muted}>
        {Boolean(p.guardedFiles) && <p>{t('guard.count', { count: p.guardedFiles ?? 0 })}</p>}
        <p>{t('background.asOf', { time: formatDate(p.evaluatedAt) })}
          {p.expiresAt && <> · {t('background.expiry', { time: formatDate(p.expiresAt) })}</>}</p>
        {p.versions?.length ? <p className="break-all">{p.versions.join(' · ')}</p> : null}
        {revision && p.policyUpdatedAt !== revision && <p className="text-[var(--status-warning-text)]">{t('background.stale')}</p>}
      </div>
      {done && (p.expiresAt && Date.parse(p.expiresAt) <= Date.now()
        ? <p className={muted}>{t('background.expired')}</p>
        : p.candidateCount > 0 ? <PreviewRows jobId={id} preview={p} /> : <p className={muted}>{t('background.empty')}</p>)}
    </>}
    {done && !p && <p className={muted}>{t('background.expired')}</p>}
    <p className={muted}>{t('background.readOnly')}</p>
  </div>;
}

export function BackgroundPreview({ repoId, name, active, disabled, revision }: {
  repoId: string; name: string; active: boolean; disabled: boolean; revision?: string;
}) {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const id = params.get('previewJob');
  const toast = useToast();
  const qc = useQueryClient();
  const enqueue = useMutation({
    mutationFn: async () => unwrap(await enqueueJob({
      body: { kind: 'retention_run', repoId, dryRun: true, expectedUpdatedAt: revision },
    })),
    onSuccess: (job) => {
      void qc.invalidateQueries({ queryKey: ['jobs'] });
      const next = new URLSearchParams(params);
      next.set('previewJob', job.id);
      setParams(next, { replace: true });
    },
    onError: (error) => {
      toast.apiError(error);
      if (error instanceof ApiError && error.status === 409) void qc.invalidateQueries({ queryKey: ['repository', repoId, 'retention'] });
    },
  });
  return <>
    <Button variant="secondary" disabled={disabled || !revision || enqueue.isPending} onClick={() => enqueue.mutate()}>
      <ListChecks className="size-4" />{t('background.start')}
    </Button>
    {active && id && <Modal open size="2xl" title={t('background.title')} description={name} onOpenChange={(open) => {
      if (!open) { const next = new URLSearchParams(params); next.delete('previewJob'); setParams(next, { replace: true }); }
    }}>
      {/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/i.test(id)
        ? <PreviewStatus key={id} id={id} repoId={repoId} revision={revision} />
        : <p role="alert" className={muted}>{t('background.wrongJob')}</p>}
      <div className="mt-4 flex items-center justify-between border-t border-[var(--border-subtle)] pt-3">
        <Link to="/jobs" className="text-xs text-[var(--accent-text)] hover:underline">{t('nav.jobs')}</Link>
        <Button size="sm" variant="secondary" onClick={() => { const next = new URLSearchParams(params); next.delete('previewJob'); setParams(next, { replace: true }); }}>
          {t('common.close')}
        </Button>
      </div>
    </Modal>}
  </>;
}
