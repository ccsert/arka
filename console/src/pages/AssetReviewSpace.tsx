import { useState } from 'react';
import { Button } from '../components/ui/Button';
import { useQuery } from '@tanstack/react-query';
import { reviewAssetSpace } from '../client/sdk.gen';
import type { DuplicateSelection, ReviewedAsset } from '../client/types.gen';
import { ErrorState } from '../components/ui/ErrorState';
import { Modal } from '../components/ui/Modal';
import { ApiError, formatBytes, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function AssetReviewSpace({ selected, duplicates, close }: { selected: ReviewedAsset[]; duplicates?: DuplicateSelection; close: () => void }) {
  const { t } = useI18n();
  const [offset, page] = useState(0);
  const targets = selected.map(({ repoId, path, sha256, holdRevision }) => ({ repoId, path, sha256, holdRevision }));
  const result = useQuery({
    queryKey: ['asset-review-space', duplicates ?? targets, offset],
    retry: false, gcTime: 0, staleTime: duplicates ? 15_000 : 0,
    queryFn: async ({ signal }) => unwrap(await reviewAssetSpace({ body: duplicates ? { duplicates, offset } : { targets }, signal })),
  });
  const data = result.data;
  return <Modal open size="2xl" title={t('review.space')} description={t('review.estimate')}
    onOpenChange={(open) => { if (!open) close(); }}>
    {result.isPending ? <p role="status">{t('common.loading')}</p>
      : result.isError ? result.error instanceof ApiError && result.error.status === 409
        ? <p role="alert" className="text-sm">{t('review.conflict')}</p>
        : <ErrorState compact error={result.error} onRetry={() => void result.refetch()} />
        : data && <div className="space-y-3 text-xs">
          <dl className="grid gap-3 border-y border-[var(--border-subtle)] py-3 sm:grid-cols-3">
            {[
              [t('review.logical', { count: duplicates?.total ?? selected.length }), data.logicalBytes],
              [t('review.registered', { count: data.total }), data.registeredBytes],
              [t('review.upper'), data.exclusiveBytes],
            ].map(([label, bytes]) => <div key={label}>
              <dt className="text-[var(--text-muted)]">{label}</dt>
              <dd className="mt-1 text-base font-semibold tabular-nums">{formatBytes(Number(bytes))}</dd>
            </div>)}
          </dl>
          {duplicates && data.total > 100 && <div className="flex items-center justify-end gap-2">
            <Button size="sm" variant="secondary" disabled={offset === 0} onClick={() => page(offset - 100)}>{t('search.prev')}</Button>
            {offset + 1}–{offset + data.items.length} / {data.total}
            <Button size="sm" variant="secondary" disabled={offset + 100 >= data.total} onClick={() => page(offset + 100)}>{t('search.next')}</Button>
          </div>}
          <div className="divide-y divide-[var(--border-subtle)]">
            {data.items.map((item) => <div key={item.poolId + item.sha256}
              className="grid items-center gap-2 py-2 sm:grid-cols-[minmax(0,1fr)_auto_auto]">
              <div className="min-w-0 space-y-1">
                <p className="break-all font-medium">{item.poolName}</p>
                <code className="text-[var(--text-muted)]" title={item.sha256}>{item.sha256.slice(0, 16)}…</code>
              </div>
              <div className="space-y-1 sm:text-right">
                <p>{t(`review.object.${item.state}`)}</p>
                <p className="text-[var(--text-muted)]">{t('review.refs', { n: item.selected, total: item.references })}</p>
              </div>
              <span className="tabular-nums sm:w-24 sm:text-right">{formatBytes(item.bytes)}</span>
            </div>)}
          </div>
          <p className="leading-5 text-[var(--text-secondary)]">{t('review.boundary')}</p>
        </div>}
  </Modal>;
}
