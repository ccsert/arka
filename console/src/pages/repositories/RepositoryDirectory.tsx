import { useInfiniteQuery } from '@tanstack/react-query';
import { ArrowUp, File, Folder } from 'lucide-react';
import { Link, useSearchParams } from 'react-router-dom';
import { browseRepositoryTree } from '../../client/sdk.gen';
import type { Repository } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { CopyButton } from '../../components/ui/CopyButton';
import { ErrorState } from '../../components/ui/ErrorState';
import { formatBytes, formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';

function directoryLink(prefix: string) {
  const params = new URLSearchParams({ tab: 'html' });
  if (prefix) params.set('dir', prefix);
  return '?' + params.toString();
}

const row = 'border-b border-[var(--border-subtle)] hover:bg-[var(--bg-hover)]';
const link = 'flex items-center gap-2 py-2.5 text-[var(--accent)] hover:underline [overflow-wrap:anywhere]';

export function RepositoryDirectory({ repo }: { repo: Repository }) {
  const { t } = useI18n();
  const [params] = useSearchParams();
  const prefix = params.get('dir') ?? '';
  const query = useInfiniteQuery({
    queryKey: ['repository', repo.id, 'directory', prefix],
    enabled: repo.type !== 'group',
    initialPageParam: '',
    queryFn: async ({ pageParam, signal }) => unwrap(await browseRepositoryTree({
      path: { id: repo.id },
      query: { prefix: prefix || undefined, cursor: pageParam || undefined, order: 'path', limit: 100 },
      signal,
    })),
    getNextPageParam: (page) => page.hasMore && page.nextCursor ? page.nextCursor : undefined,
  });
  if (repo.type === 'group') {
    return <p className="px-6 py-5 text-sm text-[var(--text-secondary)]">{t('directory.group')}</p>;
  }

  const pages = query.data?.pages ?? [];
  const current = pages[0]?.prefix ?? '';
  const parts = current.split('/').filter(Boolean);
  const parent = parts.slice(0, -1).map((part) => part + '/').join('');
  const share = new URL(directoryLink(current), window.location.href).href;

  return (
    <div className="mx-auto max-w-6xl px-4 py-4 text-xs text-[var(--text-secondary)] sm:px-6">
      <div className="flex flex-wrap items-center justify-between gap-2 pb-3">
        <nav aria-label={t('directory.title')} className="flex min-w-0 flex-wrap gap-1.5 font-mono [overflow-wrap:anywhere]">
          <Link to={directoryLink('')} className="text-[var(--accent)] hover:underline">{repo.name}/</Link>
          {parts.map((part, index) => (
            <Link key={index} className="hover:underline" aria-current={index === parts.length - 1 ? 'page' : undefined}
              to={directoryLink(parts.slice(0, index + 1).join('/') + '/')}>{part}/</Link>
          ))}
        </nav>
        {query.data && <CopyButton value={share} label={t('directory.copy')} />}
      </div>
      {repo.type === 'proxy' && <p className="pb-3">{t('directory.proxy')}</p>}
      {query.isPending && <p role="status">{t('common.loading')}</p>}
      {query.isError && <ErrorState compact error={query.error}
        onRetry={() => void (query.isFetchNextPageError ? query.fetchNextPage() : query.refetch())} />}
      {query.data && (!query.isError || query.isFetchNextPageError) && (
        <table aria-label={t('directory.title')} className="w-full table-fixed text-left">
          <thead className="border-y border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-muted)]">
            <tr>
              <th scope="col" className="px-2 py-2 font-medium">{t('directory.name')}</th>
              <th scope="col" className="hidden w-48 font-medium sm:table-cell">{t('inspector.updatedAt')}</th>
              <th scope="col" className="w-24 pr-2 text-right font-medium sm:w-32">{t('directory.size')}</th>
            </tr>
          </thead>
          <tbody className="tabular-nums">
            {current && <tr className={row}><td colSpan={3} className="px-2">
              <Link to={directoryLink(parent)} className={link}>
                <ArrowUp aria-hidden className="size-4 shrink-0" />{t('directory.parent')}
              </Link>
            </td></tr>}
            {pages.flatMap((page) => page.directories ?? []).map((dir) => (
              <tr key={dir.prefix} className={row}>
                <td className="px-2"><Link to={directoryLink(dir.prefix)} className={link}>
                  <Folder aria-hidden className="size-4 shrink-0" /><bdi>{dir.name}/</bdi>
                </Link></td>
                <td className="hidden sm:table-cell" />
                <td className="pr-2 text-right">{t('directory.files', { count: dir.itemCount })}</td>
              </tr>
            ))}
            {/* The detail endpoint resolves the native download route, including OCI and Swift. */}
            {pages.flatMap((page) => page.files ?? []).map((asset) => (
              <tr key={asset.id} className={row}>
                <td className="px-2"><Link to={'?' + new URLSearchParams({ view: 'tree', path: asset.path })} className={link}>
                  <File aria-hidden className="size-4 shrink-0 text-[var(--text-muted)]" />
                  <bdi>{asset.path.slice(current.length)}</bdi>
                </Link></td>
                <td className="hidden sm:table-cell">{formatDate(asset.updatedAt)}</td>
                <td className="pr-2 text-right">{formatBytes(asset.sizeBytes)}</td>
              </tr>
            ))}
            {pages[0]?.totalEntries === 0 && <tr><td className="px-2 py-6" colSpan={3}>{t('directory.empty')}</td></tr>}
          </tbody>
        </table>
      )}
      {query.hasNextPage && !query.isError && (
        <Button className="mt-3" variant="secondary" size="sm" disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}>{t(query.isFetching ? 'common.loading' : 'browser.loadMore')}</Button>
      )}
    </div>
  );
}
