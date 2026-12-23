import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useI18n } from '../lib/i18n';
import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { ProxyGovernanceSection } from './ProxyGovernanceSection';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { TextInput } from './ui/Input';
import { Modal } from './ui/Modal';

export function RepositoryProxyDirectory() {
  const { t } = useI18n();
  const directory = useRepositoryDirectory(true, 0);
  const [query, search] = useState('');
  const [id, edit] = useState('');
  const proxies = (directory.data?.items ?? []).filter((r) => r.type === 'proxy');
  const current = proxies.find((r) => r.id === id);
  const matches = proxies.filter((r) => r.name.toLowerCase().includes(query.trim().toLowerCase()));
  const modes = {
    inherit: t('proxyPolicy.modeInheritTitle'), direct: t('proxyPolicy.modeDirectTitle'), repo: t('proxyPolicy.modeRepoTitle'),
  };

  return <section className="min-w-0 max-w-4xl space-y-3 border-t border-[var(--border-subtle)] pt-4 text-xs xl:border-t-0 xl:border-l xl:pt-0 xl:pl-6">
    <h2 className="font-semibold">{t('outboundProxy.repositories')} · {proxies.length}</h2>
    {directory.isError ? <ErrorState compact error={directory.error} onRetry={() => void directory.refetch()} />
      : directory.isPending ? <p role="status">{t('common.loading')}</p>
      : !proxies.length ? <p className="leading-5 text-[var(--text-muted)]">{t('outboundProxy.none')}</p>
      : <>
        <TextInput value={query} onChange={search} inputLabel={t('explain.search')} placeholder={t('explain.search')} clearable />
        <ul className="max-h-96 divide-y divide-[var(--border-subtle)] overflow-y-auto">
          {matches.map((repo) => {
            const mode = repo.proxyPolicy?.outboundProxyMode;
            return <li key={repo.id} className="flex items-center justify-between gap-2 py-2">
              <div className="min-w-0">
                <Link className="break-all font-medium hover:underline" to={'/repositories/' + repo.id + '?tab=settings'}>{repo.name}</Link>
                <p className="mt-1 text-[var(--text-muted)]">
                  {mode ? modes[mode] : t('outboundProxy.legacy')}
                  {repo.proxyPolicy?.outboundBlocked && ' · ' + t('proxyPolicy.outboundBlockedBadge')}
                </p>
              </div>
              <Button variant="secondary" size="sm" aria-label={t('outboundProxy.manage', { repo: repo.name })}
                onClick={() => edit(repo.id)}>{t('common.edit')}</Button>
            </li>;
          })}
          {!matches.length && <li>{t('account.empty')}</li>}
        </ul>
      </>}
    {current && <Modal open size="2xl" title={t('outboundProxy.manage', { repo: current.name })} onOpenChange={() => edit('')}>
      <ProxyGovernanceSection repo={current} canManageRouting onSaved={() => edit('')} />
    </Modal>}
  </section>;
}
