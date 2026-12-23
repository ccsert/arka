import { useState } from 'react';
import * as Dialog from '@radix-ui/react-dialog';
import { useQuery } from '@tanstack/react-query';
import { ArrowLeft, Plus, Search, X } from 'lucide-react';
import { Link } from 'react-router-dom';
import { getUserRepositoryAccess } from '../../client/sdk.gen';
import type { AccessFinding, Repository, RepositoryAccessSource, User } from '../../client/types.gen';
import { GrantBatchDialog } from '../../components/GrantBatchDialog';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { TextInput } from '../../components/ui/Input';
import { SelectionBox } from '../../components/ui/SelectionBox';
import { useToast } from '../../components/ui/Toast';
import { unwrap } from '../../lib/api';
import { useDebouncedValue } from '../../lib/hooks';
import { useI18n } from '../../lib/i18n';
import { useRepositoryDirectory } from '../../lib/repositoryQueries';
import { RevokeGrantDialog } from './RevokeGrantDialog';

const limit = 20;
const muted = 'text-xs text-[var(--text-muted)]';
const link = 'text-[var(--accent-text)] hover:underline';

function PickRepositories({ repos, next }: { repos: Repository[]; next: (repos: Repository[]) => void }) {
  const { t } = useI18n();
  const [picked, pick] = useState<string[]>([]);
  const [query, search] = useState('');
  const matches = repos.filter((r) => r.name.toLowerCase().includes(query.trim().toLowerCase()));
  const selected = repos.filter((r) => picked.includes(r.id));
  return <>
    <div className="space-y-2 px-5 py-3">
      <TextInput clearable leftIcon={<Search size={14} />} inputLabel={t('explain.search')}
        placeholder={t('explain.search')} value={query} onChange={search} />
      <p className={muted}>{t('account.picked', { count: selected.length })}</p>
    </div>
    <div className="min-h-0 flex-1 divide-y divide-[var(--border-subtle)] overflow-y-auto px-5">
      {matches.map((r) => {
        const checked = picked.includes(r.id);
        return <div key={r.id} className="flex items-center gap-3 py-2.5 text-[13px]">
          <SelectionBox label={r.name} checked={checked} disabled={!checked && picked.length >= 100}
            onChange={() => pick(checked ? picked.filter((id) => id !== r.id) : [...picked, r.id])} />
          <span className="min-w-0 flex-1 break-all">{r.name}</span><span className={muted}>{r.format}</span>
        </div>;
      })}
      {!matches.length && <p className="py-4">{t('account.empty')}</p>}
    </div>
    <div className="flex justify-end border-t border-[var(--border-subtle)] px-5 py-3">
      <Button disabled={!selected.length} onClick={() => next(selected)}>{t('account.next')}</Button>
    </div>
  </>;
}

export function UserRepositoryAccessDialog({ user, close }: { user: User; close: () => void }) {
  const { t } = useI18n();
  const toast = useToast();
  const [search, setSearch] = useState('');
  const [input, setInput] = useState('');
  const [showPublic, togglePublic] = useState(false);
  const [choosing, choose] = useState(false);
  const [edit, change] = useState<{ repos: Repository[]; existing?: RepositoryAccessSource }>();
  const [revoke, remove] = useState<AccessFinding>();
  const q = useDebouncedValue(search.trim(), 250);
  const path = useDebouncedValue(input, 250);
  const [offset, go] = useState(0);
  const directory = useRepositoryDirectory(true, 0);
  const repos = directory.data?.items ?? [];
  const includePublic = showPublic || Boolean(path || q);
  const result = useQuery({
    queryKey: ['user-access', user.id, q, path, offset, includePublic], gcTime: 0, staleTime: 0, retry: false,
    queryFn: async ({ signal }) => unwrap(await getUserRepositoryAccess({
      path: { id: user.id }, query: { q: q || undefined, path: path || undefined, offset, limit, assignedOnly: !includePublic }, signal,
    })),
  });
  const total = result.data?.total ?? 0;
  if (offset > 0 && result.data && offset >= total) go(Math.max(0, Math.ceil(total / limit) - 1) * limit);
  const publicOnly = result.data?.publicOnly ?? 0;
  function saved() {
    choose(false);
    setSearch('');
    setInput('');
    go(0);
    void result.refetch();
  }
  return <Dialog.Root open onOpenChange={(open) => { if (!open && !edit && !revoke) close(); }}>
    <Dialog.Portal>
      <Dialog.Overlay className="fixed inset-0 z-40 bg-black/35" />
      <Dialog.Content className="lin-dialog fixed inset-y-0 right-0 z-50 flex w-full max-w-[48rem] flex-col text-xs outline-none">
        <div className="flex flex-wrap items-center gap-3 border-b border-[var(--border-subtle)] px-5 py-4">
          {choosing && <Button variant="ghost" size="sm" onClick={() => choose(false)}><ArrowLeft size={14} />{t('common.back')}</Button>}
          <div className="min-w-0 flex-1">
            <Dialog.Title className="text-base font-semibold">{t(choosing ? 'account.add' : 'explain.access')}</Dialog.Title>
            <Dialog.Description className="mt-1 break-all text-[var(--text-secondary)]">{user.username}</Dialog.Description>
          </div>
          {!choosing && !user.disabled && <Button size="sm" onClick={() => choose(true)}><Plus size={14} />{t('account.add')}</Button>}
          <Dialog.Close aria-label={t('common.close')} className="cursor-pointer rounded p-1.5 hover:bg-[var(--bg-hover)]"><X size={16} /></Dialog.Close>
        </div>
        {directory.isError && <ErrorState compact error={directory.error} onRetry={() => void directory.refetch()} />}
        {choosing ? directory.isPending ? <div className="p-5">{t('common.loading')}</div>
          : <PickRepositories repos={repos.filter((r) => r.online)} next={(list) => change({ repos: list })} /> : <>
          <div className="grid gap-2 px-5 pt-4 sm:grid-cols-2">
            <TextInput clearable leftIcon={<Search size={14} />} inputLabel={t('explain.search')} placeholder={t('explain.search')} maxLength={256}
              value={search} onChange={(v) => { setSearch(v); go(0); }} />
            <TextInput clearable inputLabel={t('explain.path')} placeholder={t('explain.path')} maxLength={2048}
              value={input} onChange={(v) => { setInput(v); go(0); }} />
          </div>
          {result.isPending || input !== path || search.trim() !== q ? <p className="p-5" role="status">{t('common.loading')}</p>
            : result.isError ? <ErrorState compact error={result.error} onRetry={() => void result.refetch()} />
              : result.data.disabled ? <p className="p-5">{t('explain.disabled')}</p> : <>
              <div className="flex min-h-12 flex-wrap items-center justify-between gap-2 px-5 py-2">
                <p role="status">{t(path ? 'explain.matches' : includePublic ? 'account.visible' : 'account.assigned', { count: total })}</p>
                {!path && !q && (publicOnly > 0 || showPublic) && <Button size="sm" variant="ghost"
                  onClick={() => { togglePublic(!showPublic); go(0); }}>{t(showPublic ? 'account.hidePublic' : 'account.showPublic', { count: publicOnly })}</Button>}
              </div>
              <div className="min-h-0 flex-1 overflow-y-auto">
                {!result.data.items.length ? <p className="px-5 py-8 text-center text-[var(--text-muted)]">{t('account.empty')}</p> :
                <table className="w-full table-fixed text-left">
                  <thead className="sticky top-0 bg-[var(--bg-subtle)] text-[var(--text-secondary)]">
                    <tr><th className="w-[33%] py-2 pl-5">{t('account.repository')}</th>
                      <th className="py-2">{t('account.origin')}</th><th className="w-[25%] py-2">{t('account.scopeTitle')}</th>
                      <th className="w-[20%] py-2 pr-5 text-right">{t('account.actions')}</th></tr>
                  </thead>
                  <tbody>{result.data.items.map((row) => {
                    const repo = repos.find((r) => r.id === row.repoId);
                    const settings = '/repositories/' + row.repoId + '?tab=settings';
                    const sources = row.sources.filter((s) => s.kind !== 'anonymous');
                    const publicRead = sources.length < row.sources.length;
                    const scoped = !path && !row.sources.some((s) => !s.pathPrefix && !s.selector && (!row.writable || s.permission !== 'read'));
                    return (sources.length ? sources : row.sources).map((s, index) =>
                      <tr className="border-t border-[var(--border-subtle)] align-top" key={row.repoId + ':' + index}>
                        {index === 0 && <td rowSpan={Math.max(1, sources.length)} className="break-all py-3 pr-2 pl-5">
                          <Link className={link + ' font-medium'} to={settings}>{row.repoName}</Link>
                          <p className="mt-1 text-[var(--text-secondary)]">{t(row.writable ? scoped ? 'explain.scopedWrite' : 'explain.write' : scoped ? 'explain.scopedRead' : 'explain.read')}</p>
                          {publicRead && !!sources.length && <p className={muted}>{t('explain.anonymous')}</p>}
                        </td>}
                        <td className="break-all py-3 pr-2">
                          <span>{t(`explain.${s.kind}`)}</span>
                          {s.team && <Link className={link + ' block'} to="/access?tab=teams">{s.team}</Link>}
                        </td>
                        <td className="break-all py-3 pr-1">
                          <span className="font-medium">{t(`grantBatch.${s.permission}`)}</span>
                          <code className="mt-1 block text-[var(--text-secondary)]">{s.selector || s.pathPrefix || t('explain.all')}</code>
                          {s.selector && s.pathPrefix && <code>{s.pathPrefix}</code>}
                        </td>
                        <td className="py-2 pr-2 max-sm:break-all">
                          <div className="flex flex-wrap justify-end max-sm:[&>button]:px-1">
                            {s.kind === 'user' && s.grantId ? <>
                              {repo && !s.selectorId && !s.selector && <Button size="sm" variant="ghost" onClick={() => change({ repos: [repo], existing: s })}>{t('common.edit')}</Button>}
                              <Button size="sm" variant="ghost" onClick={() => remove({
                                reason: 'direct', userId: user.id, subject: user.username, repoId: row.repoId, repoName: row.repoName,
                                grantId: s.grantId, selectorId: s.selectorId, selector: s.selector, pathPrefix: s.pathPrefix, permission: s.permission,
                              })}>{t('account.revoke')}</Button>
                            </> : <Link className={link + ' p-1'} to={settings}>{t('account.settings')}</Link>}
                          </div>
                        </td>
                      </tr>);
                  })}</tbody>
                </table>}
              </div>
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border-subtle)] px-5 py-3">
                <p className="min-w-48 flex-1 leading-5 text-[var(--text-muted)]">{t('account.hint')}</p>
                {(offset > 0 || total > limit) && <>
                  <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go(offset - limit)}>{t('search.prev')}</Button>
                  {Math.min(offset + 1, total)}–{Math.min(offset + limit, total)} / {total}
                  <Button size="sm" variant="secondary" disabled={offset + limit >= total} onClick={() => go(offset + limit)}>{t('search.next')}</Button>
                </>}
              </div>
            </>}
        </>}
        {edit && <GrantBatchDialog {...edit} user={user} close={() => change(undefined)} onSaved={saved} />}
        {revoke && <RevokeGrantDialog finding={revoke} close={() => remove(undefined)} done={() => {
          remove(undefined);
          toast.success(t('revoke.done', { subject: user.username, repo: revoke.repoName ?? '' }));
          saved();
        }} />}
      </Dialog.Content>
    </Dialog.Portal>
  </Dialog.Root>;
}
