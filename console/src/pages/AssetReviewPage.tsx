import { useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { RefreshCw, Search, ShieldCheck } from 'lucide-react';
import { reviewAssets } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { PageHeader } from '../components/ui/PageHeader';
import { SegmentedControl } from '../components/ui/SegmentedControl';
import { AppSelect } from '../components/ui/Select';
import { ListSkeleton } from '../components/ui/TableSkeleton';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { SelectionBox } from '../components/ui/SelectionBox';
import { AssetReviewActions } from './AssetReviewActions';
import { AssetReviewPresets } from './AssetReviewPresets';
import { useAuth } from '../lib/auth';
import { useToast } from '../components/ui/Toast';
import { assetKey, durations, maxSelection, sizes, toggleRows, views } from '../lib/reviewSelection';
import type { DuplicateSelection, ReviewedAsset } from '../client/types.gen';

const limit = 20;
const muted = 'text-xs text-[var(--text-muted)]';

export function AssetReviewPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const toast = useToast();
  const [params, setParams] = useSearchParams();
  const view = views.find((v) => v === params.get('view')) ?? 'expiring';
  const [repo, setRepo] = useState('all');
  const [search, setSearch] = useState('');
  const [duration, setDuration] = useState('90');
  const [size, setSize] = useState('0');
  const repos = useRepositoryDirectory(true, 0);
  const digest = view === 'duplicates' ? params.get('digest') ?? '' : '';
  const q = useDebouncedValue(search.trim(), 250);
  const filters = {
    view, repoId: digest || repo === 'all' ? undefined : repo, q: digest ? undefined : q || undefined,
    days: view === 'idle' ? Number(duration) : undefined, sha256: digest || undefined,
    minBytes: view === 'large' ? Number(size) * 1024 * 1024 : undefined,
  };
  const key = JSON.stringify([principal?.userId, filters]);
  const [position, setPosition] = useState({ key, offset: 0 });
  const offset = position.key === key ? position.offset : 0;
  const result = useQuery({
    queryKey: ['asset-review', principal?.userId, filters, offset], staleTime: 0,
    queryFn: async ({ signal }) => unwrap(await reviewAssets({ query: { ...filters, limit, offset, includeRevision: view === 'duplicates' || undefined }, signal })),
  });
  const total = result.data?.total ?? 0;
  const rows = result.data?.items ?? [];
  const [selection, setSelection] = useState<{ key: string; items: ReviewedAsset[]; duplicates?: DuplicateSelection }>({ key, items: [] });
  if (selection.key !== key) setSelection({ key, items: [] });
  const selected = selection.key === key ? selection.items : [];
  const duplicates = selection.key === key ? selection.duplicates : undefined;
  const revision = result.data?.revision;
  const selectFiltered = () => {
    if (!revision || !total || view !== 'duplicates') return;
    const { q, repoId, sha256 } = filters;
    setSelection({ key, items: [], duplicates: { q, repoId, sha256, total, revision } });
  };
  const ids = new Set(selected.map(assetKey));
  const select = (items: ReviewedAsset[]) => setSelection({ key, items });
  const clearRepository = (id: string) => setSelection((current) => current.key === key
    ? { key, items: current.items.filter((row) => row.repoId !== id) }
    : current);
  const toggle = (items: ReviewedAsset[]) => {
    const next = toggleRows(selected, items);
    if (next) select(next);
    else toast.error(t('review.limit', { count: maxSelection }));
  };
  const changing = !digest && q !== search.trim();
  return <div>
    <PageHeader title={t('nav.assetReview')} meta={result.data && !changing ? <span className={muted}>{t('review.count', { count: total })}</span> : undefined} actions={
      <Button variant="secondary" size="sm" disabled={result.isFetching} onClick={() => { void repos.refetch(); void result.refetch(); }}>
        <RefreshCw className={`size-3.5 ${result.isFetching ? 'motion-safe:animate-spin' : ''}`} />{t('common.refresh')}
      </Button>
    } />
    <div className="lin-toolbar flex flex-wrap items-center gap-2">
      <SegmentedControl className="max-w-full flex-wrap" value={view} onChange={(value) => setParams({ view: value })}
        options={views.map((v) => ({ value: v, label: t(`review.${v}`) }))} />
      {digest ? <div className="flex flex-wrap items-center gap-2 text-xs">
        <Button size="sm" variant="secondary" onClick={() => setParams({ view })}>{t('common.back')}</Button>
        <code className="break-all">{digest}</code><CopyButton value={digest} />
      </div> : <div className="flex min-w-0 flex-1 basis-[30rem] flex-wrap items-center gap-2">
        <TextInput value={search} onChange={setSearch} clearable maxLength={512}
          className="min-w-0 max-w-lg flex-1 basis-44" placeholder={t('review.search')} inputLabel={t('review.search')}
          leftIcon={<Search className="size-3.5" />} />
        <AppSelect searchable className="w-44 max-w-full" ariaLabel={t('review.repo')} value={repo} onValueChange={setRepo}
          options={[{ value: 'all', label: t('review.all') }, ...(repos.data?.items ?? []).filter((r) => r.type !== 'group')
            .map((r) => ({ value: r.id, label: r.name }))]} />
        {view === 'idle' && <AppSelect ariaLabel={t('review.daysLabel')} value={duration} onValueChange={setDuration}
          options={durations.map((value) => ({ value, label: t('review.days', { n: value }) }))} />}
        {view === 'large' && <AppSelect ariaLabel={t('review.sizeLabel')} value={size} onValueChange={setSize}
          options={sizes.map((value) => ({ value, label: value === '0' ? t('review.any') : '≥ ' + formatBytes(Number(value) * 1048576) }))} />}
        {principal?.userId && <AssetReviewPresets key={principal.userId} userId={principal.userId} repos={repos.data?.items ?? []}
          current={{ view, repo, search: search.trim(), size, duration }} apply={(preset) => {
            setRepo(preset.repo);
            setSearch(preset.search);
            setSize(preset.size);
            setDuration(preset.duration);
            setParams({ view: preset.view });
            setSelection({ key: '', items: [] });
            setPosition({ key: '', offset: 0 });
          }} />}
      </div>}
      {repos.isError && <ErrorState compact error={repos.error} onRetry={() => void repos.refetch()} />}
      <p className="w-full text-xs leading-5 text-[var(--text-muted)]">{t(`review.hint.${view}`)}</p>
    </div>
    {!changing && !result.isError && <AssetReviewActions key={key} filters={filters} duplicates={duplicates} selectFiltered={revision && !result.isFetching ? selectFiltered : undefined}
      stale={!!duplicates && !!result.data && (duplicates.revision !== revision || duplicates.total !== total)} total={total} rows={rows}
      repos={repos.data?.items ?? []} selected={selected} select={select} toggle={toggle} clearRepository={clearRepository} />}
    {changing ? <div role="status" aria-label={t('common.loading')}><ListSkeleton rows={5} /></div> : result.isError ? <ErrorState error={result.error} onRetry={() => void result.refetch()} />
      : result.isPending ? <div role="status" aria-label={t('common.loading')}><ListSkeleton rows={5} /></div>
      : !rows.length ? <EmptyState compact title={t('review.empty')} /> :
        <div className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)]">
          {rows.map((row) => <div key={row.repoId + '/' + row.path}
            className="grid grid-cols-[auto_minmax(0,1fr)] items-center gap-2 px-4 py-2 text-xs hover:bg-[var(--bg-hover)] md:grid-cols-[minmax(0,1fr)_6rem_10rem] md:px-6">
            <div className="flex min-w-0 items-center gap-3 max-md:col-span-2">
              <SelectionBox disabled={!!duplicates} checked={!!duplicates || ids.has(assetKey(row))} label={t('review.select', { name: row.repoName + '/' + row.path })}
                onChange={() => toggle([row])} />
              <div className="min-w-0 flex-1 space-y-0.5">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="break-all font-medium">{row.repoName}</span>
                  {view === 'duplicates' && !digest && <div className="flex items-center gap-2">
                    <code className={muted} title={row.sha256}>{row.sha256.slice(0, 16)}…</code>
                    <Button size="sm" variant="ghost" onClick={() => setParams({ view, digest: row.sha256 })}>
                      {t('review.copies', { count: row.copies ?? 0 })}
                    </Button>
                  </div>}
                  {row.held && <span className="inline-flex items-center gap-1 text-[var(--status-success-text)]">
                    <ShieldCheck className="size-3.5" />{t('review.held')}
                  </span>}
                </div>
                <Link title={row.path} aria-label={row.path} className="flex min-w-0 font-mono text-[var(--accent-text)] hover:underline"
                  to={`/repositories/${row.repoId}?${new URLSearchParams({ view: 'tree', path: row.path })}`}>
                  <span className="truncate">{row.path.slice(0, row.path.lastIndexOf('/') + 1)}</span>
                  <span className="shrink-0 truncate" style={{ maxWidth: row.path.includes('/') ? '75%' : '100%' }}>{row.path.slice(row.path.lastIndexOf('/') + 1)}</span>
                </Link>
              </div>
            </div>
            <span className="font-medium tabular-nums max-md:pl-7 md:text-right">{formatBytes(row.sizeBytes)}</span>
            <div className="text-right tabular-nums max-md:flex max-md:flex-wrap max-md:justify-end max-md:gap-x-2">
              <div className={muted}>{t(view === 'idle' ? 'review.downloaded' : view === 'expiring' ? 'review.expires' : 'inspector.updatedAt')}</div>
              <span>{formatDate(view === 'idle' ? row.lastDownloadedAt : view === 'expiring' ? row.heldUntil : row.updatedAt)}</span>
            </div>
          </div>)}
        </div>}
    {!changing && (total > limit || offset > 0) && <div className="flex items-center justify-end gap-2 px-4 py-3 text-xs tabular-nums md:px-6">
      <Button size="sm" variant="secondary" disabled={!offset} onClick={() => setPosition({ key, offset: offset - limit })}>{t('search.prev')}</Button>
      {Math.min(offset + 1, total)}–{Math.min(offset + limit, total)} / {total}
      <Button size="sm" variant="secondary" disabled={offset + limit >= total} onClick={() => setPosition({ key, offset: offset + limit })}>{t('search.next')}</Button>
    </div>}
  </div>;
}
