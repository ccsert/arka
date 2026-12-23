import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { enqueueJob, getRepositoryRetention } from '../client/sdk.gen';
import type { Repository, ReviewedAsset } from '../client/types.gen';
import { HoldActions } from '../components/RetentionHolds';
import { Button } from '../components/ui/Button';
import { ErrorState } from '../components/ui/ErrorState';
import { Modal } from '../components/ui/Modal';
import { SelectionBox } from '../components/ui/SelectionBox';
import { ApiError, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { exportReview } from '../lib/reviewExport';

export const assetKey = (row: ReviewedAsset) => JSON.stringify([row.repoId, row.path, row.sha256, row.holdRevision]);

type Batch = { id: string; name: string; hosted: boolean; rows: ReviewedAsset[] };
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
          <h3 className="break-all font-medium">{group.name} · {t('review.count', { count: group.rows.length })}</h3>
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

export function AssetReviewActions({ rows, repos, selected, select }: {
  rows: ReviewedAsset[]; repos: Repository[]; selected: ReviewedAsset[]; select: (rows: ReviewedAsset[]) => void;
}) {
  const { t } = useI18n();
  const [dialog, setDialog] = useState<{ preview: boolean; groups: Batch[] }>();
  const all = selected.length === rows.length;
  const open = (preview: boolean) => setDialog({ preview, groups: groupRows(selected, repos) });
  return <div className="flex flex-wrap items-center gap-3 px-6 pb-3 text-xs">
    <SelectionBox checked={all} mixed={!all && !!selected.length} label={t('review.selectAll')} onChange={() => select(all ? [] : rows)} />
    <span className="mr-auto">{t('review.selected', { count: selected.length })}</span>
    <Button size="sm" variant="secondary" onClick={() => exportReview(selected.length ? selected : rows)}>
      {t(selected.length ? 'review.export' : 'review.page')}
    </Button>
    <Button size="sm" variant="secondary" disabled={!selected.length} onClick={() => open(false)}>{t('review.protect')}</Button>
    <Button size="sm" variant="secondary" disabled={!selected.length} onClick={() => open(true)}>{t('review.preview')}</Button>
    {dialog && <BatchDialog {...dialog} close={() => setDialog(undefined)} clear={(id) => select(selected.filter((r) => r.repoId !== id))} />}
  </div>;
}
