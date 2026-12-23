import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, History, House, Search, Star, Users } from 'lucide-react';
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
import { useAuth } from '../../lib/auth';
import { isPlatformAdmin } from '../../lib/m2Payloads';
import { reportBuild } from '../../lib/reportPreferences';
import { TeamHomeDialog, useReportPreferences } from './ReportPreferences';

const limit = 20;
const basename = (path: string) => path.slice(path.lastIndexOf('/') + 1);
const folder = (path: string) => path.slice(0, path.lastIndexOf('/') + 1);

export function ReportCatalog({ repo, back, publicMode }: { repo: Repository; back: string; publicMode: boolean }) {
  const { principal } = useAuth();
  const userId = publicMode ? '' : principal?.userId ?? '';
  return <Catalog key={repo.id + userId} repo={repo} back={back} userId={userId} admin={!publicMode && isPlatformAdmin(principal)} />;
}

function Catalog({ repo, back, userId, admin }: { repo: Repository; back: string; userId: string; admin: boolean }) {
  const { t } = useI18n();
  const { prefs, current, settings, save, toggle, busy, canImport } = useReportPreferences(repo.id, userId);
  const [favorites, setFavorites] = useState(false);
  const [teamPath, setTeamPath] = useState<string>();
  const [params, setParams] = useSearchParams();
  const [search, setSearch] = useState('');
  const filename = params.get('historyName') ?? '';
  const preview = params.get('preview') ?? '';
  const q = useDebouncedValue(search.trim(), 250);
  const paths = favorites ? prefs.favorites : undefined;
  const filter = JSON.stringify([userId, filename, q, paths]);
  const [position, go] = useState({ filter, offset: 0 });
  const offset = filter === position.filter ? position.offset : 0;
  const catalog = useQuery({
    queryKey: ['repository', repo.id, 'reports', filter, offset], enabled: paths?.length !== 0,
    queryFn: async ({ signal }) => unwrap(await listRepositoryReports({
      path: { id: repo.id }, query: { paths, q: q || undefined, filename: filename || undefined, offset, limit }, signal,
    })),
    staleTime: 0, gcTime: 0,
  });
  function update(field: 'historyName' | 'preview', value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(field, value);
    else next.delete(field);
    if (field === 'historyName') { setSearch(''); setFavorites(false); }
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
      {(catalog.data || paths?.length === 0) && <span className="text-[var(--text-muted)]">{t('reports.count', { count: total })}</span>}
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
    {userId && settings.isError && <ErrorState compact error={settings.error} onRetry={() => void settings.refetch()} />}
    {current && <div className="flex flex-wrap items-center gap-2">
      <Button size="sm" variant={favorites ? 'primary' : 'secondary'} aria-pressed={favorites}
        onClick={() => { update('historyName', ''); setFavorites(!favorites); }}>
        <Star className="size-3.5" />{t('reports.favorites')}
      </Button>
      {prefs.home && <>
        <Button size="sm" variant="secondary" onClick={() => update('preview', prefs.home)}>
          <House className="size-3.5" />{t('reports.openHome')}
        </Button>
        <Button size="sm" variant="ghost" disabled={busy} onClick={() => save({ ...prefs, home: '' })}>{t('reports.clearHome')}</Button>
      </>}
      {current.items.map((h) => h.path && <Button key={h.teamId} size="sm" variant="secondary"
        onClick={() => update('preview', h.path!)}>
        <Users className="size-3.5" />{t('reports.teamLink', { name: h.teamName })}
      </Button>)}
      {admin && current.items.some((h) => h.path) && <Button size="sm" variant="ghost"
        onClick={() => setTeamPath('')}>{t('reports.clearTeam')}</Button>}
      {canImport && <Button size="sm" variant="secondary" disabled={busy} onClick={() => save(prefs, false, true)}>{t('reports.import')}</Button>}
      {(current.unavailableHome || current.unavailableFavorites > 0) && <Button size="sm" variant="ghost"
        disabled={busy} onClick={() => save(prefs, true)}>{t('reports.clean')}</Button>}
      <span className="text-[var(--text-muted)]">{t('reports.synced')}</span>
    </div>}
    {teamPath !== undefined && admin && current && <TeamHomeDialog id={repo.id} path={teamPath}
      settings={current} close={() => setTeamPath(undefined)} />}
    {paths?.length === 0 ? <p className="py-8 text-center">{t('reports.noFavorites')}</p> : catalog.isError ? <ErrorState error={catalog.error} onRetry={() => void catalog.refetch()} />
      : catalog.isPending ? <p role="status">{t('common.loading')}</p>
      : !items.length ? <p className="py-8 text-center text-[var(--text-muted)]">{t('reports.empty')}</p> :
        <div className="divide-y divide-[var(--border-subtle)] border-y border-[var(--border-subtle)]">
          {items.map((item) => {
            const dir = folder(item.path);
            const name = basename(item.path);
            const build = reportBuild(item.path);
            const pinned = prefs.favorites.includes(item.path);
            const isHome = prefs.home === item.path;
            const starLabel = t(pinned ? 'reports.remove' : 'reports.add');
            const homeLabel = t(isHome ? 'reports.clearHome' : 'reports.setHome');
            return <div key={item.path} className="flex flex-wrap items-center justify-between gap-3 py-3">
              <div className="min-w-0 flex-1 basis-56 space-y-1">
                <div className="break-all text-sm font-medium">{name}{build && <span className="ml-2 text-xs text-[var(--text-secondary)]">{t('reports.build', { n: build.number })}</span>}</div>
                <Link className="break-all font-mono text-[var(--accent-text)] hover:underline"
                  to={'?' + new URLSearchParams({ tab: 'html', dir })}>{dir || repo.name + '/'}</Link>
              </div>
              <span className="tabular-nums text-[var(--text-secondary)]">{formatDate(item.updatedAt)} · {formatBytes(item.sizeBytes)}</span>
              <div className="flex flex-wrap gap-2">
                {current && <>
                  <Button size="sm" variant="ghost" title={starLabel} aria-label={starLabel + ' · ' + item.path}
                    disabled={busy} aria-pressed={pinned} onClick={() => toggle(item.path)}>
                    <Star className="size-3.5" fill={pinned ? 'currentColor' : 'none'} />
                  </Button>
                  {item.previewable && <Button size="sm" variant="ghost" title={homeLabel} aria-label={homeLabel + ' · ' + item.path}
                    disabled={busy} aria-pressed={isHome} onClick={() => save({ ...prefs, home: isHome ? '' : item.path })}>
                    <House className="size-3.5" fill={isHome ? 'currentColor' : 'none'} />
                  </Button>}
                  {admin && item.previewable && <Button size="sm" variant="ghost" title={t('reports.setTeam')}
                    aria-label={t('reports.setTeam') + ' · ' + item.path} onClick={() => setTeamPath(item.path)}>
                    <Users className="size-3.5" />
                  </Button>}
                </>}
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
