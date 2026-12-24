import { retentionInputsChanged } from '../lib/retentionRevision';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { changeRetentionHolds, listRetentionHolds } from '../client/sdk.gen';
import type { DuplicateSelection, RetentionHold, RetentionHoldTarget } from '../client/types.gen';
import { ApiError, formatDate, unwrap, unwrapVoid } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { Modal } from './ui/Modal';
import { AppSelect } from './ui/Select';
import { AppSwitch } from './ui/Switch';
import { useToast } from './ui/Toast';

const muted = 'text-xs leading-5 text-[var(--text-muted)]';
const limit = 20;

function useHolds(id: string, offset: number, path?: string) {
  return useQuery({
    queryKey: ['repository', id, 'holds', offset, path], retry: false, staleTime: 0,
    queryFn: async ({ signal }) => unwrap(await listRetentionHolds({ path: { id }, query: { offset, limit, path }, signal })),
  });
}

function HoldStatus({ item }: { item: RetentionHold }) {
  const { t } = useI18n();
  return <span className={item.state === 'active' ? muted : 'text-xs text-[var(--status-warning-text)]'}>
    {t(`holds.${item.state}`)} · {item.expiresAt ? formatDate(item.expiresAt) : t('holds.forever')}
  </span>;
}

export function HoldActions({ id, targets, stale, done, extendAfter, duplicates, permanent = 0 }: {
  duplicates?: DuplicateSelection; permanent?: number;
  id: string; targets: RetentionHoldTarget[]; stale?: boolean; done?: () => void; extendAfter?: number;
}) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const toast = useToast();
  const periods = ['7', '30', '90', '365', '0'].filter((n) => !extendAfter || n === '0' || Date.now() + Number(n) * 86400000 > extendAfter);
  const [days, setDays] = useState(periods.includes('30') ? '30' : periods[0] ?? '0');
  const [review, setReview] = useState<{ release: boolean; items: RetentionHoldTarget[] }>();
  const existing = !duplicates && targets.every((v) => v.revision > 0);
  const save = useMutation({
    mutationFn: async (batch: NonNullable<typeof review>) => unwrapVoid(await changeRetentionHolds({
      path: { id }, body: {
        extendOnly: extendAfter !== undefined || undefined,
        action: batch.release ? 'release' : 'protect', days: batch.release ? 0 : Number(days),
        duplicates, targets: duplicates ? undefined : batch.items.map(({ path, sha256, revision }) => ({ path, sha256, revision })),
      },
    })),
    onSuccess: () => {
      retentionInputsChanged(qc, id);
      void qc.invalidateQueries({ queryKey: ['asset-review'] });
      toast.success(t('holds.saved'));
      done?.();
    },
    onError: (err) => {
      if (err instanceof ApiError && err.status === 409) toast.error(t('holds.conflict'));
      else toast.apiError(err);
    },
    onSettled: () => {
      setReview(undefined);
      void qc.invalidateQueries({ queryKey: ['repository', id] });
    },
  });
  const period = (n: string) => n === '0' ? t('holds.forever') : t('holds.days', { n });
  return <div className="space-y-2 text-xs">
    {extendAfter === undefined && <p className={muted}>{t('holds.scope')}</p>}
    {review ? <div className="space-y-2 rounded-md border border-[var(--border-subtle)] p-3">
      <p className="font-medium">{t(review.release ? 'holds.reviewRelease' : 'holds.review', {
        count: duplicates ? duplicates.total - permanent : review.items.length, period: period(days),
      })}</p>
      {duplicates && <p className="break-all text-[var(--text-secondary)]">{t('review.filterScope', { filter: duplicates.sha256 || duplicates.q || t('review.duplicates') })}</p>}
      <div className="max-h-32 space-y-1 overflow-auto">
        {review.items.map((item) => <div key={item.path} className="break-all font-mono">
          {item.path} <span className={muted} title={item.sha256}>{item.sha256.slice(0, 12)}…</span>
        </div>)}
      </div>
      {existing && extendAfter === undefined && <p className="text-[var(--status-warning-text)]">{t('holds.effect')}</p>}
      <div className="flex flex-wrap justify-end gap-2">
        <Button size="sm" variant="secondary" disabled={save.isPending} onClick={() => setReview(undefined)}>{t('common.cancel')}</Button>
        <Button size="sm" variant={review.release ? 'danger' : 'primary'} disabled={save.isPending} onClick={() => save.mutate(review)}>
          {t(review.release ? 'holds.confirmRelease' : 'holds.confirm')}
        </Button>
      </div>
    </div> : <div className="flex flex-wrap items-end gap-2">
      {!stale && <>
        <AppSelect className="min-w-36" ariaLabel={t('holds.duration')} value={days} onValueChange={setDays}
          options={periods.map((value) => ({ value, label: period(value) }))} />
        <Button size="sm" variant="secondary" onClick={() => setReview({ release: false, items: targets })}>
          {t(existing ? 'holds.change' : 'holds.create')}
        </Button>
      </>}
      {existing && extendAfter === undefined && <Button variant="danger" size="sm" onClick={() => setReview({ release: true, items: targets })}>{t('holds.release')}</Button>}
    </div>}
  </div>;
}

export function AssetHold({ id, path, sha256 }: { id: string; path: string; sha256: string }) {
  const { t } = useI18n();
  const query = useHolds(id, 0, path);
  if (query.isError) return <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />;
  if (!query.data) return <p className={muted}>{t('common.loading')}</p>;
  const item = query.data.items?.[0];
  return <div className="space-y-2 border-t border-[var(--border-subtle)] pt-3">
    <p className="text-sm font-medium">{t('holds.title')}</p>
    {item && <HoldStatus item={item} />}
    <HoldActions key={item?.revision ?? sha256} id={id} stale={item && (item.state === 'unmatched' || item.sha256 !== sha256)}
      targets={[item ?? { path, sha256, revision: 0 }]} />
  </div>;
}

export function HoldManager({ id, name, busy, changed }: {
  id: string; name: string; busy: boolean; changed: () => void;
}) {
  const { t } = useI18n();
  const [open, setOpen] = useState(false);
  const [offset, go] = useState(0);
  const [selected, select] = useState<number[]>([]);
  const query = useHolds(id, offset);
  const page = query.data;
  const items = page?.items ?? [];
  const chosen = items.filter((item) => selected.includes(item.revision));
  const reset = (n: number) => { select([]); go(n); };
  return <>
    <Button size="sm" variant="secondary" disabled={busy} onClick={() => { reset(0); setOpen(true); void query.refetch(); }}>
      <span>{t('holds.list')}{page && <> · {page.total}</>}</span>
      {Boolean(page?.expiring) && (
        <span className="border-l border-[var(--border-subtle)] pl-1.5 text-[var(--status-warning-text)]">
          {t('holds.soon', { count: page?.expiring ?? 0 })}
        </span>
      )}
    </Button>
    {open && <Modal open size="xl" title={t('holds.list')} description={name} onOpenChange={setOpen}>
      <div className="space-y-3">
        <p className={muted}>{t('holds.intro')}</p>
        {query.isError ? <ErrorState compact error={query.error} onRetry={() => void query.refetch()} />
          : !page ? <p className={muted}>{t('common.loading')}</p>
          : !page.total ? <p className={muted}>{t('holds.empty')}</p> : <>
            <div className="max-h-[40vh] divide-y divide-[var(--border-subtle)] overflow-auto">
              {items.map((item) => <div key={item.revision} className="flex flex-wrap items-center justify-between gap-2 py-2">
                <div className="min-w-0 break-all"><AppSwitch label={item.path} description={item.sha256.slice(0, 12) + '…'}
                  checked={selected.includes(item.revision)} onCheckedChange={(on) => select((prev) =>
                    on ? [...prev, item.revision] : prev.filter((v) => v !== item.revision))} /></div>
                <HoldStatus item={item} />
              </div>)}
            </div>
            {(offset > 0 || page.total > limit) && <div className="flex justify-end gap-2">
              <Button size="sm" variant="secondary" disabled={!offset} onClick={() => reset(offset - limit)}>{t('search.prev')}</Button>
              <Button size="sm" variant="secondary" disabled={offset + limit >= page.total} onClick={() => reset(offset + limit)}>{t('search.next')}</Button>
            </div>}
            {chosen.length > 0 && <HoldActions key={chosen.map((item) => item.revision).join(',')} id={id} targets={chosen}
              stale={chosen.some((v) => v.state === 'unmatched')} done={() => { reset(0); changed(); }} />}
          </>}
      </div>
    </Modal>}
  </>;
}
