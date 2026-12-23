import { useEffect, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { enqueueJob, getRepositoryRetention, reviewAssets, reviewAssetSpace } from '../client/sdk.gen';
import type { DuplicateSelection, Repository, ReviewedAsset, ReviewedRepository } from '../client/types.gen';
import { HoldActions } from '../components/RetentionHolds';
import { Button } from '../components/ui/Button';
import { ErrorState } from '../components/ui/ErrorState';
import { Modal } from '../components/ui/Modal';
import { SelectionBox } from '../components/ui/SelectionBox';
import { ApiError, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { collectReviewCsv, downloadReview, exportReview } from '../lib/reviewExport';
import { assetKey, type ReviewFilter } from '../lib/reviewSelection';
import { useToast } from '../components/ui/Toast';
import { AssetReviewSpace } from './AssetReviewSpace';

type Batch = { subset?: DuplicateSelection; group?: ReviewedRepository; id: string; name: string; hosted: boolean; rows: ReviewedAsset[] };
function groupRows(rows: ReviewedAsset[], repos: Repository[]) {
  const groups = new Map<string, Batch>();
  for (const row of rows) {
    const id = row.repoId;
    const group: Batch = groups.get(id) ?? {
      id, name: row.repoName, hosted: repos.some((r) => r.id === id && r.type === 'hosted'), rows: [],
    };
    group.rows.push(row);
    groups.set(id, group);
  }
  return Array.from(groups.values());
}

function BatchHolds({ group, done }: { group: Batch; done: () => void }) {
  const { t } = useI18n();
  const [saved, setSaved] = useState(false);
  if (saved) return <p role="status">{t('holds.saved')}</p>;
  if (!group.hosted) return <p>{t('review.hosted')}</p>;
  if (group.subset && group.group) {
    const { paths, permanent, latestExpiry } = group.group;
    return <>
      {permanent > 0 && <p>{t('review.permanent', { count: permanent })}</p>}
      {permanent < paths && <HoldActions id={group.id} targets={[]} duplicates={group.subset} permanent={permanent}
        extendAfter={latestExpiry ? Date.parse(latestExpiry) : 0} done={() => { setSaved(true); done(); }} />}
    </>;
  }
  const rows = group.rows.filter((row) => !row.held || row.heldUntil);
  return <>
    {rows.length < group.rows.length && <p>{t('review.permanent', { count: group.rows.length - rows.length })}</p>}
    {rows.length > 0 && <HoldActions id={group.id} done={() => { setSaved(true); done(); }}
      extendAfter={Math.max(0, ...rows.map((row) => row.heldUntil ? Date.parse(row.heldUntil) : 0))}
      targets={rows.map(({ path, sha256, holdRevision }) => ({ path, sha256, revision: holdRevision }))} />}
  </>;
}

type PreviewResult = { jobId: string } | { error: unknown } | { missing: true };

function BatchDialog({ groups, preview, close, clear }: {
  groups: Batch[]; preview: boolean; close: () => void; clear: (id: string) => void;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const [results, setResults] = useState<Record<string, PreviewResult>>({});
  const run = useMutation({
    mutationFn: async () => {
      for (const { id } of groups) {
        let result: PreviewResult;
        try {
          const policy = unwrap(await getRepositoryRetention({ path: { id } }));
          const job = unwrap(await enqueueJob({
            body: { kind: 'retention_run', repoId: id, dryRun: true, expectedUpdatedAt: policy.updatedAt },
          }));
          result = { jobId: job.id };
        } catch (error) {
          result = error instanceof ApiError && error.status === 404 ? { missing: true } : { error };
        }
        setResults((prev) => ({ ...prev, [id]: result }));
      }
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: ['jobs'] }),
  });
  return <Modal open size="xl" title={t(preview ? 'review.preview' : 'review.protect')}
    description={t(preview ? 'review.scope' : 'review.extend', { count: groups.length })}
    onOpenChange={(open) => { if (!open && !run.isPending) close(); }}>
    {!preview && <p className="mb-2 text-xs text-[var(--text-secondary)]">{t('holds.scope')}</p>}
    <div className="divide-y divide-[var(--border-subtle)] text-xs">
      {groups.map((group) => {
        const result = results[group.id];
        const retention = '/repositories/' + group.id + '?tab=retention';
        return <section key={group.id} className="space-y-2 py-3">
          <h3 className="break-all font-medium">{group.name} · {t('review.count', { count: group.subset?.total ?? group.rows.length })}</h3>
          {!preview ? <BatchHolds group={group} done={() => clear(group.id)} />
            : !result ? null : 'error' in result ? <ErrorState compact error={result.error} />
              : <Link className="text-[var(--accent-text)] hover:underline"
                to={'jobId' in result ? retention + '&previewJob=' + result.jobId : retention}>
                {t('jobId' in result ? 'review.open' : 'review.configure')}
              </Link>}
        </section>;
      })}
    </div>
    {preview && !run.isSuccess && <Button size="sm" disabled={run.isPending} onClick={() => run.mutate()}>
      {t(run.isPending ? 'common.loading' : 'review.start')}
    </Button>}
  </Modal>;
}

function ExportAll({ filters, total, revision }: { filters: ReviewFilter; total: number; revision?: string }) {
  const { t } = useI18n();
  const toast = useToast();
  const [progress, setProgress] = useState(0);
  const stop = useRef<AbortController | null>(null);
  useEffect(() => () => stop.current?.abort(), []);
  const download = useMutation({
    mutationFn: async (count: number) => {
      const controller = new AbortController();
      stop.current = controller;
      setProgress(0);
      const csv = await collectReviewCsv(count, async (offset, limit) => {
        const page = unwrap(await reviewAssets({
          query: { ...filters, offset, limit, includeRevision: true }, signal: controller.signal,
        }));
        if (revision && page.revision !== revision) throw new Error(t('review.incomplete'));
        return page;
      }, setProgress, controller.signal);
      if (controller.signal.aborted) return;
      if (csv) downloadReview(csv);
      else toast.error(t('review.incomplete'));
    },
    onError: (err) => { if (!stop.current?.signal.aborted) toast.apiError(err); },
    onSettled: () => { stop.current = null; },
  });
  if (download.isPending) return <Button size="sm" variant="secondary" onClick={() => stop.current?.abort()}>
    {t('background.cancelExport', { count: progress, total: download.variables })}
  </Button>;
  return <Button size="sm" variant="secondary" disabled={!total} onClick={() => download.mutate(total)}>
    {t('review.exportAll', { count: total })}
  </Button>;
}

export function AssetReviewActions({ rows, repos, selected, select, toggle, clearRepository, filters, total, duplicates, selectFiltered, stale }: {
  duplicates?: DuplicateSelection; selectFiltered?: () => void; stale: boolean;
  rows: ReviewedAsset[]; repos: Repository[]; selected: ReviewedAsset[];
  clearRepository: (id: string) => void;
  select: (rows: ReviewedAsset[]) => void; toggle: (rows: ReviewedAsset[]) => void; filters: ReviewFilter; total: number;
}) {
  const { t } = useI18n();
  const [dialog, setDialog] = useState<{ preview: boolean; groups: Batch[] }>();
  const [inspect, setInspect] = useState(false);
  const [analysis, setAnalysis] = useState<{ rows: ReviewedAsset[]; duplicates?: DuplicateSelection }>();
  const summary = useQuery({
    queryKey: ['asset-review-space', duplicates, 0], enabled: Boolean(duplicates) && !stale,
    gcTime: 0, retry: false, refetchOnWindowFocus: false,
    queryFn: async ({ signal }) => unwrap(await reviewAssetSpace({ body: { duplicates }, signal })),
  });
  const groups = summary.data?.repositories?.items;
  const ready = duplicates ? !summary.isError && !stale && !summary.isFetching && !!groups?.length : !!selected.length;
  const changed = useRef(false);
  const ids = new Set(selected.map(assetKey));
  const pageCount = rows.filter((row) => ids.has(assetKey(row))).length;
  const all = !!rows.length && pageCount === rows.length;
  function open(preview: boolean) {
    if (!ready) return;
    changed.current = false;
    setDialog({ preview, groups: duplicates && groups ? groups.map((group) => ({
      id: group.repoId, name: group.repoName, rows: [], group,
      hosted: repos.some((r) => r.id === group.repoId && r.type === 'hosted'),
      subset: { ...duplicates, repoId: group.repoId, revision: group.revision, total: group.paths },
    })) : groupRows(selected, repos) });
  }
  return <div className="flex flex-wrap items-center gap-2 px-4 pb-3 text-xs md:px-6">
    <SelectionBox checked={!!duplicates || all} mixed={!duplicates && !all && !!pageCount} disabled={!rows.length && !duplicates}
      label={t(duplicates ? 'review.clear' : 'review.selectAll')} onChange={() => duplicates ? select([]) : toggle(rows)} />
    <div className="mr-auto flex flex-wrap items-center gap-1">
      {duplicates ? <>
        <span role="status" className="font-medium text-[var(--accent-text)]">
          {t('review.filtered', { count: duplicates.total })} {summary.isFetching && t('common.loading')}
        </span>
        <Button size="sm" variant="ghost" onClick={() => select([])}>{t('review.clear')}</Button>
      </> : <>
        {selected.length ? <>
          <Button size="sm" variant="ghost" onClick={() => setInspect(true)}>{t('review.across', { count: selected.length })}</Button>
          <Button size="sm" variant="ghost" onClick={() => select([])}>{t('review.clear')}</Button>
        </> : <span className="ml-1">{t('review.selected', { count: 0 })}</span>}
        {filters.view === 'duplicates' && total > rows.length &&
          <Button size="sm" variant="ghost" disabled={!selectFiltered} onClick={selectFiltered}>
            {t('review.selectFiltered', { count: total })}
          </Button>}
      </>}
    </div>
    {!duplicates && <Button size="sm" variant="secondary" disabled={!selected.length && !rows.length}
      onClick={() => exportReview(selected.length ? selected : rows)}>
      {t(selected.length ? 'review.export' : 'review.page')}
    </Button>}
    {!stale && <ExportAll filters={filters} total={total} revision={duplicates?.revision} />}
    <Button size="sm" variant="secondary" disabled={!ready} onClick={() => setAnalysis({ rows: selected, duplicates })}>{t('review.space')}</Button>
    <Button size="sm" variant="secondary" disabled={!ready || !repos.length} onClick={() => open(false)}>{t('review.protect')}</Button>
    <Button size="sm" variant="secondary" disabled={!ready} onClick={() => open(true)}>{t('review.preview')}</Button>
    {duplicates && (stale || summary.isError) && <div className="w-full" role="alert">
      {stale || (summary.error instanceof ApiError && summary.error.status === 409)
        ? <p className="text-[var(--status-warning-text)]">{t('review.conflict')}</p>
        : <ErrorState compact error={summary.error} onRetry={() => void summary.refetch()} />}
    </div>}
    {analysis && <AssetReviewSpace selected={analysis.rows} duplicates={analysis.duplicates} close={() => setAnalysis(undefined)} />}
    {dialog && <BatchDialog {...dialog} close={() => {
      setDialog(undefined);
      if (changed.current) select([]);
    }} clear={(id) => { if (duplicates) changed.current = true; else clearRepository(id); }} />}
    {inspect && <Modal open title={t('review.across', { count: selected.length })} description={t('review.snapshot')}
      onOpenChange={setInspect} size="xl">
      <div className="divide-y divide-[var(--border-subtle)] text-xs">
        {selected.map((row) => <div className="flex items-center gap-3 py-2" key={assetKey(row)}>
          <span className="min-w-0 flex-1 break-all">{row.repoName}/{row.path}</span>
          <code title={row.sha256}>{row.sha256.slice(0, 12)}…</code>
          <Button size="sm" variant="ghost" onClick={() => {
            toggle([row]);
            if (selected.length === 1) setInspect(false);
          }}>{t('review.remove')}</Button>
        </div>)}
      </div>
    </Modal>}
  </div>;
}
