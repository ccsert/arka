import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, History, Search } from 'lucide-react';
import { Link, useSearchParams } from 'react-router-dom';
import { listRepositoryReports } from '../../client/sdk.gen';
import type { Repository } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { TextInput } from '../../components/ui/Input';
import { formatBytes, formatDate, unwrap } from '../../lib/api';
import { useDebouncedValue } from '../../lib/hooks';
import { useI18n } from '../../lib/i18n';
import { StaticReport } from './StaticReport';

const limit = 20;
const basename = (path: string) => path.slice(path.lastIndexOf('/') + 1);
const folder = (path: string) => path.slice(0, path.lastIndexOf('/') + 1);

export function ReportCatalog({ repo, back }: { repo: Repository; back: string }) {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const [search, setSearch] = useState('');
  const filename = params.get('historyName') ?? '';
  const preview = params.get('preview') ?? '';
  const q = useDebouncedValue(search.trim(), 250);
  const filter = JSON.stringify([filename, q]);
  const [position, go] = useState({ filter, offset: 0 });
  const offset = filter === position.filter ? position.offset : 0;
  const catalog = useQuery({
    queryKey: ['repository', repo.id, 'reports', filter, offset],
    queryFn: async ({ signal }) => unwrap(await listRepositoryReports({
      path: { id: repo.id }, query: { q: q || undefined, filename: filename || undefined, offset, limit }, signal,
    })),
    staleTime: 0, gcTime: 0,
  });
  function update(field: 'historyName' | 'preview', value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(field, value);
    else next.delete(field);
    if (field === 'historyName') setSearch('');
    setParams(next, { replace: Boolean(preview) });
  }
  const items = catalog.data?.items ?? [];
  const total = catalog.data?.total ?? 0;
  const index = '/browse/' + [repo.name, ...folder(preview).split('/').filter(Boolean)].map(encodeURIComponent).join('/') + '/';
  return <div className="mx-auto max-w-6xl space-y-4 px-4 py-4 text-xs sm:px-6">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <Link to={back} className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline">
        <ArrowLeft className="size-3.5" />{t('directory.title')}
      </Link>
      {catalog.data && <span className="text-[var(--text-muted)]">{t('reports.count', { count: total })}</span>}
    </div>
    <div className="flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0 space-y-1">
        <h2 className="break-all text-sm font-semibold">{filename ? t('reports.named', { name: filename }) : t('reports.title')}</h2>
        <p className="text-[var(--text-secondary)]">{t('reports.hint')}</p>
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        {filename && <Button size="sm" variant="secondary" onClick={() => update('historyName', '')}>{t('reports.all')}</Button>}
        <TextInput className="w-64 max-w-full" inputLabel={t('reports.search')} placeholder={t('reports.search')} clearable
          leftIcon={<Search className="size-3.5" />} value={search} maxLength={512} onChange={setSearch} />
      </div>
    </div>
    {catalog.isError ? <ErrorState error={catalog.error} onRetry={() => void catalog.refetch()} />
      : catalog.isPending ? <p role="status">{t('common.loading')}</p>
      : !items.length ? <p className="py-8 text-center text-[var(--text-muted)]">{t('reports.empty')}</p> :
        <div className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)]">
          {items.map((item) => {
            const dir = folder(item.path);
            const name = basename(item.path);
            return <div key={item.path} className="flex flex-wrap items-center justify-between gap-3 py-3">
              <div className="min-w-0 flex-1 basis-56 space-y-1">
                <div className="break-all text-sm font-medium">{name}</div>
                <Link className="break-all font-mono text-[var(--accent-text)] hover:underline"
                  to={'?' + new URLSearchParams({ tab: 'html', dir })}>{dir || repo.name + '/'}</Link>
              </div>
              <span className="tabular-nums text-[var(--text-secondary)]">{formatDate(item.updatedAt)} · {formatBytes(item.sizeBytes)}</span>
              <div className="flex flex-wrap gap-2">
                {!filename && <Button size="sm" variant="ghost" onClick={() => update('historyName', name)}>
                  <History className="size-3.5" />{t('reports.history')}
                </Button>}
                {item.previewable ? <Button size="sm" variant="secondary" onClick={() => update('preview', item.path)}>{t('directory.preview')}</Button>
                  : <Link className="text-[var(--accent-text)] hover:underline" to={'?' + new URLSearchParams({ view: 'tree', path: item.path })}>{t('directory.tooLarge')}</Link>}
              </div>
            </div>;
          })}
        </div>}
    {(offset > 0 || total > limit) && <div className="flex items-center justify-end gap-2">
      <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go({ filter, offset: offset - limit })}>{t('search.prev')}</Button>
      {Math.min(offset + 1, total)}–{Math.min(offset + limit, total)} / {total}
      <Button size="sm" variant="secondary" disabled={offset + limit >= total} onClick={() => go({ filter, offset: offset + limit })}>{t('search.next')}</Button>
    </div>}
    {preview && <StaticReport key={preview} path={preview} repoId={repo.id} index={index}
      reports={items.filter((item) => item.previewable).map((item) => item.path)}
      show={(path) => update('preview', path)} close={() => update('preview', '')} />}
  </div>;
}
