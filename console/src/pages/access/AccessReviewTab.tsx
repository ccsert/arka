import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { RefreshCw } from 'lucide-react';
import { reviewAccess } from '../../client/sdk.gen';
import type { AccessFinding, User } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { EmptyState } from '../../components/ui/EmptyState';
import { ErrorState } from '../../components/ui/ErrorState';
import { SegmentedControl } from '../../components/ui/SegmentedControl';
import { AppSelect } from '../../components/ui/Select';
import { ListSkeleton } from '../../components/ui/TableSkeleton';
import { formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { RevokeGrantDialog } from './RevokeGrantDialog';
import { UserRepositoryAccessDialog } from './UserRepositoryAccessDialog';

const kinds = ['redundant', 'broad', 'idle'] as const;
const limit = 20;
export function AccessReviewTab({ users }: { users: User[] }) {
  const { t } = useI18n();
  const [kind, change] = useState<typeof kinds[number]>('redundant');
  const [days, duration] = useState('90');
  const [offset, go] = useState(0);
  const [user, inspect] = useState<User>();
  const [finding, revoke] = useState<AccessFinding>();
  const [receipt, setReceipt] = useState<AccessFinding>();
  const query = { kind, days: kind === 'idle' ? Number(days) : undefined, limit, offset };
  const review = useQuery({
    queryKey: ['access-review', query], staleTime: 0, gcTime: 0,
    queryFn: async ({ signal }) => unwrap(await reviewAccess({ query, signal })),
  });
  const total = review.data?.total ?? 0;
  return <div className="space-y-3 px-4 py-4 text-xs md:px-6">
    <div className="flex flex-wrap items-center gap-3">
      <SegmentedControl value={kind} className="max-w-full flex-wrap" onChange={(v) => { change(v); go(0); }}
        options={kinds.map((value) => ({ value, label: t(`accessReview.${value}`) }))} />
      {kind === 'idle' && <AppSelect className="w-44" ariaLabel={t('review.daysLabel')} value={days}
        onValueChange={(value) => { duration(value); go(0); }}
        options={['30', '60', '90', '180', '365'].map((value) => ({ value, label: t('review.days', { n: value }) }))} />}
      <Button variant="secondary" size="sm" className="ml-auto" disabled={review.isFetching} onClick={() => void review.refetch()}>
        <RefreshCw className={`size-3.5 ${review.isFetching ? 'motion-safe:animate-spin' : ''}`} />{t('common.refresh')}
      </Button>
    </div>
    <div className="flex flex-wrap justify-between gap-2 text-[var(--text-secondary)]">
      <p className="max-w-3xl leading-5">{t(`accessReview.hint.${kind}`)}</p>
      {review.data && <span role="status">{t('accessReview.count', { count: total })}</span>}
    </div>
    {receipt?.grantId && <div role="status" className="flex flex-wrap items-center gap-3 rounded border border-[var(--border-subtle)] px-3 py-2">
      <span className="break-all">{t('revoke.done', { subject: receipt.subject, repo: receipt.repoName ?? '' })}</span>
      <Link className="text-[var(--accent-text)] hover:underline" to={'/audits?q=' + receipt.grantId}>{t('revoke.history')}</Link>
      <Button size="sm" variant="ghost" className="ml-auto" onClick={() => setReceipt(undefined)}>{t('common.close')}</Button>
    </div>}
    {review.isError ? <ErrorState error={review.error} onRetry={() => void review.refetch()} />
      : review.isPending ? <div role="status" aria-label={t('common.loading')}><ListSkeleton rows={4} /></div>
        : !review.data.items.length ? <EmptyState compact title={t('accessReview.empty')} /> :
          <div className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)]">
            {review.data.items.map((row, i) => {
              const account = users.find((u) => u.id === row.userId);
              return <div key={i} className="grid items-center gap-3 py-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)_minmax(0,1.5fr)_auto]">
                <div className="min-w-0 break-all">
                  <p className="font-medium">{row.subject}</p>
                  <span className="text-[var(--text-muted)]">{t(row.teamId ? 'grantBatch.team' : 'grantBatch.user')}</span>
                </div>
                {row.repoId ? <div className="min-w-0 space-y-1 break-all">
                  <Link to={'/repositories/' + row.repoId + '?tab=settings'} className="text-[var(--accent-text)] hover:underline">{row.repoName}</Link>
                  <div>{row.permission && t(`grantBatch.${row.permission}`)} · <code>{row.pathPrefix || t('grantBatch.whole')}</code></div>
                  {row.selector && <code>{row.selector}</code>}
                </div> : <span>{row.lastActivity ? formatDate(row.lastActivity) : t('accessReview.unknown')}</span>}
                <span className="text-[var(--text-secondary)]">{t(`accessReview.reason.${row.reason}`)}</span>
                <div className="flex flex-wrap items-center gap-2 sm:justify-end">
                {account ? <Button variant="secondary" size="sm" onClick={() => inspect(account)}>{t('explain.access')}</Button>
                  : row.teamId && <Link className="text-[var(--accent-text)]" to="/access?tab=teams">{t('access.tabTeams')}</Link>}
                {row.grantId && row.repoId && <>
                  <Button variant="secondary" size="sm" onClick={() => revoke(row)}>{t('revoke.preview')}</Button>
                  <Link className="text-[var(--accent-text)] hover:underline" to={'/audits?q=' + row.grantId}>{t('revoke.history')}</Link>
                </>}
                </div>
              </div>;
            })}
          </div>}
    {(offset > 0 || total > limit) && <div className="flex items-center justify-end gap-2">
      <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go(offset - limit)}>{t('search.prev')}</Button>
      {Math.min(offset + 1, total)}–{Math.min(offset + limit, total)} / {total}
      <Button size="sm" variant="secondary" disabled={offset + limit >= total} onClick={() => go(offset + limit)}>{t('search.next')}</Button>
    </div>}
    {finding && <RevokeGrantDialog finding={finding} close={() => revoke(undefined)}
      done={() => {
        setReceipt(finding);
        revoke(undefined);
        if (offset > 0 && review.data?.items.length === 1) go(offset - limit);
      }} />}
    {user && <UserRepositoryAccessDialog user={user} close={() => inspect(undefined)} />}
  </div>;
}
