import { useState } from 'react';
import { ReportCatalog } from './ReportCatalog';
import { ReportHomeLink } from './ReportPreferences';
import { StaticReport } from './StaticReport';
import { useInfiniteQuery } from '@tanstack/react-query';
import { ArrowUp, ExternalLink, File, Folder } from 'lucide-react';
import { Link, useSearchParams } from 'react-router-dom';
import { browseRepositoryTree } from '../../client/sdk.gen';
import type { Repository, RetentionHoldTarget } from '../../client/types.gen';
import { HoldActions } from '../../components/RetentionHolds';
import { AppSwitch } from '../../components/ui/Switch';
import { AssetDownloadLink } from '../../components/AssetDownloadLink';
import { Button } from '../../components/ui/Button';
import { CopyButton } from '../../components/ui/CopyButton';
import { ErrorState } from '../../components/ui/ErrorState';
import { formatBytes, formatDate, getStoredToken, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { directoryLink, standaloneIndex } from '../../lib/directoryLinks';

const row = 'lin-row border-b';
const link = 'flex items-center gap-2 py-2.5 text-[var(--accent-text)] hover:underline [overflow-wrap:anywhere]';

export function RepositoryDirectory({ repo, publicMode, manageHolds, standalone = false }: { standalone?: boolean; repo: Repository; publicMode: boolean; manageHolds: boolean }) {
  const { t } = useI18n();
  const [params, setParams] = useSearchParams();
  const [targets, setTargets] = useState<RetentionHoldTarget[]>();
  const filename = params.get('report') ?? '';
  const prefix = params.get('dir') ?? '';
  const query = useInfiniteQuery({
    queryKey: ['repository', repo.id, 'directory', prefix],
    initialPageParam: '',
    queryFn: async ({ pageParam, signal }) => unwrap(await browseRepositoryTree({
      path: { id: repo.id },
      query: {
        prefix: prefix || undefined, cursor: pageParam || undefined, order: 'path', limit: 100,
        includeMembers: repo.type === 'group' || undefined, mergeMembers: repo.type === 'group' || undefined,
      },
      signal,
    })),
    getNextPageParam: (page) => page.hasMore && page.nextCursor ? page.nextCursor : undefined,
  });
  const pages = query.data?.pages ?? [];
  const merged = pages[0]?.merged;
  const current = pages[0]?.prefix ?? '';
  const parts = current.split('/').filter(Boolean);
  const parent = parts.slice(0, -1).map((part) => part + '/').join('');
  const index = standaloneIndex(repo, current, Boolean(getStoredToken()));
  const repoURL = (publicMode ? '/public' : '') + '/repositories/' + repo.id;
  const share = new URL(index.startsWith('/directory/') ? index : directoryLink(current), window.location.href).href;
  const files = pages.flatMap((page) => page.files ?? []);
  const reports = pages[0]?.htmlReports ? files.filter((a) => /\.html?$/i.test(a.path) && a.sizeBytes <= 1024 * 1024) : [];
  const report = pages[0]?.htmlReports && /^[^/\\]+\.html?$/i.test(filename) ? current + filename : '';
  function showReport(path?: string) {
    const dir = path ? path.slice(0, path.lastIndexOf('/') + 1) : current;
    const next = new URLSearchParams(directoryLink(dir));
    if (path) next.set('report', path.slice(dir.length));
    setParams(next, { replace: Boolean(report) });
  }

  if (!standalone && pages[0]?.htmlReports && params.get('catalog') === '1') {
    return <ReportCatalog publicMode={publicMode} repo={repo} back={directoryLink(current)} />;
  }
  return (
    <div className="text-[13px] text-[var(--text-secondary)]">
      <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3 md:px-6">
        <nav aria-label={t('directory.title')} className="flex min-w-0 flex-wrap items-center gap-1.5 font-medium [overflow-wrap:anywhere]">
          <Link to={directoryLink('')} className="text-[var(--accent-text)] hover:underline">{repo.name}/</Link>
          {parts.map((part, index) => (
            <Link key={index} className="hover:underline" aria-current={index === parts.length - 1 ? 'page' : undefined}
              to={directoryLink(parts.slice(0, index + 1).join('/') + '/')}>{part}/</Link>
          ))}
        </nav>
        {query.data && <div className="flex flex-wrap items-center gap-3 text-xs">
          {!standalone && pages[0]?.htmlReports && !publicMode && <ReportHomeLink id={repo.id} directory={directoryLink(current)} />}
          {!standalone && pages[0]?.htmlReports && <Link className="font-medium text-[var(--accent-text)] hover:underline"
            to={directoryLink(current) + '&catalog=1'}>{t('reports.title')}</Link>}
          {manageHolds && files.length > 0 && <Button size="sm" variant="secondary"
            onClick={() => setTargets(targets ? undefined : [])}>{t(targets ? 'common.cancel' : 'holds.batch')}</Button>}
          <CopyButton value={share} label={t('directory.copy')} />
          {!standalone && <a href={index} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-[var(--accent-text)] hover:underline">
            <ExternalLink className="size-3.5" />{t('directory.standalone')}
          </a>}
        </div>}
      </div>
      {repo.type === 'proxy' && <p className="px-4 pb-3 text-xs md:px-6">{t('directory.proxy')}</p>}
      {targets && <div className="mx-4 mb-3 space-y-2 md:mx-6 rounded-md border border-[var(--border-subtle)] p-3">
        <p>{t('holds.choose', { count: targets.length })}</p>
        {targets.length > 0 && <HoldActions key={JSON.stringify(targets)} id={repo.id} targets={targets} done={() => setTargets(undefined)} />}
      </div>}
      {query.isPending && <p role="status">{t('common.loading')}</p>}
      {query.isError && <ErrorState compact error={query.error}
        onRetry={() => void (query.isFetchNextPageError ? query.fetchNextPage() : query.refetch())} />}
      {repo.type === 'group' && query.data && !query.isError && <div className="mb-4 space-y-2 px-4 text-xs md:px-6">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{t('directory.priority')}</span>
          <ol className="flex max-h-28 flex-wrap gap-1.5 overflow-y-auto">
            {pages[0]?.members?.map((member, i) => (
              <li key={member.id}>
                <Link className="flex items-center gap-2 rounded-md border border-[var(--border-subtle)] px-2 py-1 hover:bg-[var(--bg-hover)]"
                  to={(standalone ? '/directory/' : (publicMode ? '/public' : '') + '/repositories/') + member.id + directoryLink(current)}>
                  <span className="tabular-nums text-[var(--text-muted)]">{i + 1}</span>
                  <span className="break-all text-[var(--text-primary)]">{member.name}</span>
                </Link>
              </li>
            ))}
          </ol>
          {!pages[0]?.members?.length && <span>{t('directory.noMembers')}</span>}
        </div>
        <p className="leading-5">{t(merged ? 'directory.mergeHint' : 'directory.group')}
          {merged && pages[0]?.hasProxy && <> {t('directory.proxyHint')}</>}
        </p>
      </div>}
      {(repo.type !== 'group' || merged) && query.data && (!query.isError || query.isFetchNextPageError) && (
        <table aria-label={t('directory.title')} className="w-full table-fixed text-left">
          <thead className="border-y border-[var(--border-subtle)] bg-[var(--bg-subtle)] text-[var(--text-muted)]">
            <tr>
              <th scope="col" className="py-2 pl-4 pr-2 font-medium md:pl-6">{t('directory.name')}</th>
              {merged && <th scope="col" className="hidden w-56 font-medium md:table-cell">{t('directory.source')}</th>}
              <th scope="col" className="hidden w-48 font-medium sm:table-cell">{t('inspector.updatedAt')}</th>
              <th scope="col" className="w-28 pr-4 text-right font-medium md:w-40 md:pr-6">{t('directory.size')}</th>
            </tr>
          </thead>
          <tbody className="tabular-nums">
            {current && <tr className={row}><td colSpan={merged ? 4 : 3} className="pl-4 pr-2 md:pl-6">
              <Link to={directoryLink(parent)} className={link}>
                <ArrowUp aria-hidden className="size-4 shrink-0" />{t('directory.parent')}
              </Link>
            </td></tr>}
            {pages.flatMap((page) => page.directories ?? []).map((dir) => (
              <tr key={dir.prefix} className={row}>
                <td className="pl-4 pr-2 md:pl-6"><Link to={directoryLink(dir.prefix)} className={link}>
                  <Folder aria-hidden className="size-4 shrink-0" /><bdi>{dir.name}/</bdi>
                </Link></td>
                {merged && <td className="hidden md:table-cell" />}
                <td className="hidden sm:table-cell" />
                <td className="pr-4 text-right md:pr-6">{t('directory.files', { count: dir.itemCount })}</td>
              </tr>
            ))}
            {pages.flatMap((page) => page.groupFiles ?? []).map((asset) => {
              const source = <div className="break-all py-1 pr-2">{asset.source}
                {asset.otherSources > 0 && <span className="ml-2 inline-block text-[var(--text-muted)]">
                  {t('directory.others', { count: asset.otherSources })}
                </span>}
              </div>;
              return <tr key={asset.path} className={row}>
                <td className="pl-4 pr-2 md:pl-6">
                  <div className="flex items-center gap-1">
                    <AssetDownloadLink path={asset.downloadPath} filename={asset.path.slice(current.length)}
                      authenticated={Boolean(getStoredToken())} showFilename />
                    <CopyButton value={new URL(asset.downloadPath, window.location.origin).href} title={t('directory.copyGroup')} />
                  </div>
                  <div className="pb-1 md:hidden">{source}</div>
                </td>
                <td className="hidden md:table-cell">{source}</td>
                <td className="hidden sm:table-cell">{formatDate(asset.updatedAt)}</td>
                <td className="pr-4 text-right md:pr-6">{formatBytes(asset.sizeBytes)}</td>
              </tr>;
            })}
            {files.map((asset) => (
              <tr key={asset.id} className={row}>
                <td className="pl-4 pr-2 md:pl-6"><div className="flex flex-wrap items-center gap-x-2">
                {targets && <AppSwitch ariaLabel={t('holds.select', { path: asset.path })} checked={targets.some((v) => v.path === asset.path)}
                  disabled={targets.length >= 100 && !targets.some((v) => v.path === asset.path)}
                  onCheckedChange={(on) => setTargets(on ? [...targets, { path: asset.path, sha256: asset.sha256, revision: 0 }]
                    : targets.filter((v) => v.path !== asset.path))} />}
                {standalone && asset.downloadUrl ? (
                  <AssetDownloadLink path={asset.downloadUrl} filename={asset.path.slice(current.length)} authenticated showFilename />
                ) : (
                  <Link to={repoURL + '?' + new URLSearchParams({ view: 'tree', path: asset.path })} className={link}>
                    <File aria-hidden className="size-4 shrink-0 text-[var(--text-muted)]" />
                    <bdi>{asset.path.slice(current.length)}</bdi>
                  </Link>
                )}
                {pages[0]?.htmlReports && /\.html?$/i.test(asset.path) && (asset.sizeBytes <= 1024 * 1024
                  ? <Button variant="secondary" size="sm" onClick={() => showReport(asset.path)}>{t('directory.preview')}</Button>
                  : <span className="text-[var(--text-muted)]">{t('directory.tooLarge')}</span>)}
                </div></td>
                <td className="hidden sm:table-cell">{formatDate(asset.updatedAt)}</td>
                <td className="pr-4 text-right md:pr-6">{formatBytes(asset.sizeBytes)}</td>
              </tr>
            ))}
            {pages[0]?.totalEntries === 0 && <tr><td className="px-4 py-8 text-center md:px-6" colSpan={merged ? 4 : 3}>{t('directory.empty')}</td></tr>}
          </tbody>
        </table>
      )}
      {report && query.data && <StaticReport key={report} repoId={repo.id} path={report}
        index={index} reports={reports.map((file) => file.path)} show={showReport} close={() => showReport()} />}
      {query.hasNextPage && !query.isError && (
        <Button className="mx-4 my-3 md:mx-6" variant="secondary" size="sm" disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}>{t(query.isFetching ? 'common.loading' : 'browser.loadMore')}</Button>
      )}
    </div>
  );
}
