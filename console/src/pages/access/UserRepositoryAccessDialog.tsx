import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { getUserRepositoryAccess } from '../../client/sdk.gen';
import type { User } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { TextInput } from '../../components/ui/Input';
import { Modal } from '../../components/ui/Modal';
import { unwrap } from '../../lib/api';
import { useDebouncedValue } from '../../lib/hooks';
import { useI18n } from '../../lib/i18n';

const limit = 20;
export function UserRepositoryAccessDialog({ user, close }: { user: User; close: () => void }) {
  const { t } = useI18n();
  const [search, setSearch] = useState('');
  const [input, setInput] = useState('');
  const q = useDebouncedValue(search.trim(), 250);
  const path = useDebouncedValue(input, 250);
  const [offset, go] = useState(0);
  const result = useQuery({
    queryKey: ['user-access', user.id, q, path, offset], gcTime: 0, staleTime: 0, retry: false,
    queryFn: async ({ signal }) => unwrap(await getUserRepositoryAccess({
      path: { id: user.id }, query: { q: q || undefined, path: path || undefined, offset, limit }, signal,
    })),
  });
  const total = result.data?.total ?? 0;
  return <Modal open size="2xl" title={t('explain.access') + ' · ' + user.username}
    description={t('explain.scope')} onOpenChange={(open) => { if (!open) close(); }}>
    <div className="space-y-3 text-xs">
      <div className="grid gap-2 sm:grid-cols-2">
        <TextInput clearable inputLabel={t('explain.search')} placeholder={t('explain.search')} maxLength={256}
          value={search} onChange={(v) => { setSearch(v); go(0); }} />
        <TextInput clearable inputLabel={t('explain.path')} placeholder={t('explain.path')} maxLength={2048}
          value={input} onChange={(v) => { setInput(v); go(0); }} />
      </div>
      {result.isPending || input !== path || search.trim() !== q ? <p role="status">{t('common.loading')}</p>
        : result.isError ? <ErrorState compact error={result.error} onRetry={() => void result.refetch()} />
          : result.data.disabled ? <p>{t('explain.disabled')}</p> : <>
            <p role="status">{t(path ? 'explain.matches' : 'explain.available', { count: total })}</p>
            <div className="divide-y divide-[var(--border-subtle)]">
              {result.data.items.map((repo) => <section key={repo.repoId} className="space-y-2 py-3">
                <h3 className="flex flex-wrap items-center justify-between gap-2 font-medium">
                  <Link to={'/repositories/' + repo.repoId} className="break-all text-[var(--accent-text)] hover:underline">{repo.repoName}</Link>
                  <span>{!path && !repo.sources.some((s) => !s.pathPrefix && !s.selector && (!repo.writable || s.permission !== 'read'))
                    ? t(repo.writable ? 'explain.scopedWrite' : 'explain.scopedRead')
                    : t(repo.writable ? 'explain.write' : 'explain.read')}</span>
                </h3>
                {repo.sources.map((source, i) => <div key={i} className="flex flex-wrap items-center gap-x-3 gap-y-1 break-all text-[var(--text-secondary)]">
                  <span>{t(`explain.${source.kind}`)}{source.team && ' · ' + source.team}</span>
                  <span>{t(`grantBatch.${source.permission}`)}</span>
                  {!source.pathPrefix && !source.selector && <span>{t('explain.all')}</span>}
                  {source.pathPrefix && <code>{source.pathPrefix}</code>}
                  {source.selector && <code>{source.selector}</code>}
                </div>)}
              </section>)}
            </div>
            {(offset > 0 || total > limit) && <div className="flex items-center justify-end gap-2">
              <Button size="sm" variant="secondary" disabled={!offset} onClick={() => go(offset - limit)}>{t('search.prev')}</Button>
              {Math.min(offset + 1, total)}–{Math.min(offset + limit, total)} / {total}
              <Button size="sm" variant="secondary" disabled={offset + limit >= total} onClick={() => go(offset + limit)}>{t('search.next')}</Button>
            </div>}
          </>}
    </div>
  </Modal>;
}
