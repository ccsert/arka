import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { ArchiveRestore, ArrowUpRight, RefreshCw, Search } from 'lucide-react';
import { listRecoveryBatches } from '../client/sdk.gen';
import type { RecoveryEntry, RecoveryPage as BatchPage } from '../client/types.gen';
import { Button } from '../components/ui/Button';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { FormatIcon } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { Modal } from '../components/ui/Modal';
import { PageHeader } from '../components/ui/PageHeader';
import { AppSelect } from '../components/ui/Select';
import { StatusBadge } from '../components/ui/StatusBadge';
import { ListSkeleton } from '../components/ui/TableSkeleton';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { HistoryPaths } from './repositories/RetentionOperations';
import { RestoreAction } from './repositories/RetentionRecovery';

const sources = {
  scheduled: 'bin.scheduled', manual: 'bin.manual', file: 'recovery.file',
  directory: 'recovery.directory', tags: 'recovery.tags',
} as const;
const sourceKeys = Object.keys(sources) as RecoveryEntry['source'][];
const muted = 'text-xs leading-5 text-[var(--text-secondary)]';
const link = 'inline-flex items-center gap-1 text-xs text-[var(--accent)] hover:underline';
const limit = 20;

function Totals({ page }: { page: BatchPage }) {
  const { t } = useI18n();
  return <div className="border-b border-[var(--border-subtle)] bg-[var(--bg-subtle)] px-4 py-3 md:px-6">
    <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5">
      {([
        ['bin.batches', page.total], ['bin.soon', page.expiring], ['bin.logical', formatBytes(page.logicalBytes)],
        ['bin.held', formatBytes(page.heldBytes)], ['bin.shared', formatBytes(page.sharedBytes)],
      ] as const).map(([key, value]) => <div key={key}>
        <dt className={muted}>{t(key)}</dt>
        <dd className="text-lg font-semibold tabular-nums">{value}</dd>
      </div>)}
    </dl>
    <p className="mt-2 text-xs leading-5 text-[var(--text-muted)]">{t('bin.storage')}{' '}
      <Link to="/storage-pools" className={link}>{t('nav.storagePools')}<ArrowUpRight className="size-3" /></Link>
    </p>
  </div>;
}

function BatchDialog({ row, close }: { row: RecoveryEntry; close: () => void }) {
  const { t } = useI18n();
  return <Modal open size="xl" title={t('bin.inspect')} description={row.name} onOpenChange={(open) => { if (!open) close(); }}>
    <div className="space-y-3">
      <div className={muted}>
        <p>{t(sources[row.source])} · {t('bin.deleted', { time: formatDate(row.recordedAt) })}</p>
        <code className="break-all">{row.planId}</code>
        {row.target && <p className="break-all font-mono">{row.target}</p>}
      </div>
      <p className="text-sm">{t('bin.whole')}</p>
      <RestoreAction id={row.repoId} name={row.name} row={row} onRestored={close} />
      <h3 className="text-sm font-medium">{t('bin.files', { count: row.files })}</h3>
      <HistoryPaths id={row.repoId} planId={row.planId} manual={!!row.target} />
    </div>
  </Modal>;
}

export function RecoveryPage() {
  const { t } = useI18n();
  const [text, setText] = useState('');
  const q = useDebouncedValue(text.trim(), 300);
  const [source, setSource] = useState<RecoveryEntry['source']>();
  const [hours, setHours] = useState(0);
  const [offset, go] = useState(0);
  const [selected, select] = useState<RecoveryEntry>();
  const query = { q: q || undefined, source, expiresWithinHours: hours, offset, limit };
  const batches = useQuery({
    queryKey: ['recovery-bin', query], staleTime: 0, refetchInterval: 60_000,
    queryFn: async ({ signal }) => unwrap(await listRecoveryBatches({ query, signal })),
  });
  const page = batches.data;
  useEffect(() => {
    if (page && offset && offset >= page.total) go(Math.max(0, Math.floor((page.total - 1) / limit) * limit));
  }, [page, offset]);
  const filtered = !!(text || source || hours);
  return <div>
    <PageHeader title={t('bin.title')} subtitle={t('bin.subtitle')} actions={
      <Button variant="secondary" size="sm" disabled={batches.isFetching} onClick={() => void batches.refetch()}>
        <RefreshCw className={`size-3.5 ${batches.isFetching ? 'motion-safe:animate-spin' : ''}`} />{t('common.refresh')}
      </Button>
    } />
    <div className="lin-toolbar flex flex-wrap items-center gap-2">
      <div className="min-w-0 max-w-md flex-1 basis-72">
        <TextInput inputLabel={t('bin.search')} placeholder={t('bin.search')} value={text} maxLength={1024}
          onChange={(value) => { setText(value); go(0); }} leftIcon={<Search className="size-3.5" />} clearable />
      </div>
      <AppSelect ariaLabel={t('bin.source')} className="w-full sm:w-52" value={source ?? 'all'}
        onValueChange={(v) => { setSource(sourceKeys.find((s) => s === v)); go(0); }}
        options={[{ value: 'all', label: t('bin.all') }, ...sourceKeys.map((value) => ({ value, label: t(sources[value]) }))]} />
      <AppSelect ariaLabel={t('bin.expiry')} className="w-full sm:w-44" value={String(hours)}
        onValueChange={(v) => { setHours(Number(v)); go(0); }}
        options={[{ value: '0', label: t('bin.any') }, { value: '24', label: t('bin.within', { hours: 24 }) },
          { value: '72', label: t('bin.within', { hours: 72 }) }, { value: '168', label: t('bin.week') }]} />
      {filtered && <Button variant="ghost" size="sm" onClick={() => { setText(''); setSource(undefined); setHours(0); go(0); }}>
        {t('common.clearFilters')}
      </Button>}
    </div>
    {batches.isError ? <ErrorState error={batches.error} onRetry={() => void batches.refetch()} />
      : !page ? <ListSkeleton rows={4} />
      : !page.total ? <EmptyState icon={<ArchiveRestore className="h-4 w-4" />} title={t(filtered ? 'bin.noMatches' : 'recovery.binEmpty')} />
      : <>
        <Totals page={page} />
        {page.items?.map((row) => {
          const soon = Date.parse(row.recoverUntil) - Date.now() <= 86_400_000;
          return <article key={row.planId} className="lin-row flex flex-wrap items-center gap-3 border-b border-[var(--border-subtle)] px-4 py-3 md:px-6">
            <div className="min-w-0 flex-1 basis-64 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <Link className="inline-flex min-w-0 items-center gap-2 break-all text-sm font-medium hover:underline"
                  to={'/repositories/' + row.repoId + '?tab=retention&history=bin'}>
                  <FormatIcon format={row.format} size="sm" />{row.name}
                </Link>
                <StatusBadge tone="neutral" dot={false}>{t(sources[row.source])}</StatusBadge>
              </div>
              {row.target && <p className="break-all font-mono text-xs">{row.target}</p>}
              {row.matchedPath && row.matchedPath !== row.target && <p className={muted}>
                {t('bin.match')} <code className="break-all">{row.matchedPath}</code>
              </p>}
              <p className={muted}>{t('bin.deleted', { time: formatDate(row.recordedAt) })} · <code title={row.planId}>{row.planId.slice(0, 8)}</code></p>
            </div>
            <div className="space-y-1 text-xs tabular-nums sm:text-right">
              <p>{t(row.files === 1 ? 'bin.one' : 'bin.size', { count: row.files, size: formatBytes(row.logicalBytes) })}</p>
              <p className={soon ? 'text-[var(--status-warning-text)]' : muted}>{t('recovery.until', { time: formatDate(row.recoverUntil) })}</p>
            </div>
            <Button size="sm" variant="secondary" onClick={() => select(row)}>{t('bin.inspect')}</Button>
          </article>;
        })}
        {page.total > limit && <div className="flex items-center justify-end gap-2 px-4 py-3 text-xs tabular-nums md:px-6">
          <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go(offset - limit)}>{t('search.prev')}</Button>
          {offset + 1}–{Math.min(offset + limit, page.total)} / {page.total}
          <Button size="sm" variant="secondary" disabled={offset + limit >= page.total} onClick={() => go(offset + limit)}>{t('search.next')}</Button>
        </div>}
      </>}
    {selected && <BatchDialog row={selected} close={() => select(undefined)} />}
  </div>;
}
