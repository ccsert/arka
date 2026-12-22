import { useState } from 'react';
import { StaticReport } from './StaticReport';
import { useInfiniteQuery } from '@tanstack/react-query';
import { ArrowUp, ExternalLink, File, Folder } from 'lucide-react';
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

export function RepositoryDirectory({ repo, publicMode }: { repo: Repository; publicMode: boolean }) {
  const { t } = useI18n();
  const [report, setReport] = useState<string>();
  const [params] = useSearchParams();
  const prefix = params.get('dir') ?? '';
  const query = useInfiniteQuery({
    queryKey: ['repository', repo.id, 'directory', prefix],
    initialPageParam: '',
    queryFn: async ({ pageParam, signal }) => unwrap(await browseRepositoryTree({
      path: { id: repo.id },
      query: { prefix: prefix || undefined, cursor: pageParam || undefined, order: 'path', limit: 100, includeMembers: repo.type === 'group' || undefined },
      signal,
    })),
    getNextPageParam: (page) => page.hasMore && page.nextCursor ? page.nextCursor : undefined,
  });
  const pages = query.data?.pages ?? [];
  const current = pages[0]?.prefix ?? '';
  const parts = current.split('/').filter(Boolean);
  const parent = parts.slice(0, -1).map((part) => part + '/').join('');
  const index = '/browse/' + [repo.name, ...parts].map(encodeURIComponent).join('/') + '/';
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
        {query.data && <div className="flex flex-wrap items-center gap-3">
          <CopyButton value={share} label={t('directory.copy')} />
          <a href={index} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-[var(--accent)] hover:underline">
            <ExternalLink className="size-3.5" />{t('directory.standalone')}
          </a>
        </div>}
      </div>
      {query.data && !repo.anonymousRead && <p className="pb-3">{t('directory.auth')}</p>}
      {repo.type === 'proxy' && <p className="pb-3">{t('directory.proxy')}</p>}
      {query.isPending && <p role="status">{t('common.loading')}</p>}
      {query.isError && <ErrorState compact error={query.error}
        onRetry={() => void (query.isFetchNextPageError ? query.fetchNextPage() : query.refetch())} />}
      {repo.type === 'group' && query.data && <>
        <p className="mb-3 text-sm">{t('directory.group')}</p>
        <ol className="border-t border-[var(--border-subtle)]">
          {pages[0]?.members?.map((member, i) => (
            <li className={row} key={member.id}>
              <Link className={link} to={(publicMode ? '/public' : '') + '/repositories/' + member.id + directoryLink(current)}>
                <span className="w-6 text-center tabular-nums text-[var(--text-muted)]">{i + 1}</span>
                <Folder className="size-4" />{member.name}
              </Link>
            </li>
          ))}
        </ol>
        {!pages[0]?.members?.length && <p className="py-4">{t('directory.noMembers')}</p>}
      </>}
      {repo.type !== 'group' && query.data && (!query.isError || query.isFetchNextPageError) && (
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
                <td className="px-2"><div className="flex flex-wrap items-center gap-x-2"><Link to={'?' + new URLSearchParams({ view: 'tree', path: asset.path })} className={link}>
                  <File aria-hidden className="size-4 shrink-0 text-[var(--text-muted)]" />
                  <bdi>{asset.path.slice(current.length)}</bdi>
                </Link>
                {pages[0]?.htmlReports && /\.html?$/i.test(asset.path) && (asset.sizeBytes <= 1024 * 1024
                  ? <Button variant="secondary" size="sm" onClick={() => setReport(asset.path)}>{t('directory.preview')}</Button>
                  : <span className="text-[var(--text-muted)]">{t('directory.tooLarge')}</span>)}
                </div></td>
                <td className="hidden sm:table-cell">{formatDate(asset.updatedAt)}</td>
                <td className="pr-2 text-right">{formatBytes(asset.sizeBytes)}</td>
              </tr>
            ))}
            {pages[0]?.totalEntries === 0 && <tr><td className="px-2 py-6" colSpan={3}>{t('directory.empty')}</td></tr>}
          </tbody>
        </table>
      )}
      {report && query.data && <StaticReport key={report} repoId={repo.id} path={report}
        index={index} close={() => setReport(undefined)} />}
      {query.hasNextPage && !query.isError && (
        <Button className="mt-3" variant="secondary" size="sm" disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}>{t(query.isFetching ? 'common.loading' : 'browser.loadMore')}</Button>
      )}
    </div>
  );
}
