import { Terminal } from 'lucide-react';
import { Link } from 'react-router-dom';
import type { Repository } from '../client/types.gen';
import { useI18n } from '../lib/i18n';
import { CopyButton } from './ui/CopyButton';

export function RepositoryClientEndpoint({ repo, publicMode = false, compact = false }: {
  repo: Pick<Repository, 'id' | 'name' | 'format' | 'endpointUrl'>;
  publicMode?: boolean;
  compact?: boolean;
}) {
  const { t } = useI18n();
  if (repo.format === 'oci') {
    return <Link to={(publicMode ? '/public/repositories/' : '/repositories/') + encodeURIComponent(repo.id) + '?tab=snippets'}
      title={t('oci.clientSetup')} aria-label={t('oci.clientSetup')}
      className="inline-flex max-w-full items-center gap-1.5 rounded px-1 py-0.5 text-xs text-[var(--accent-text)] hover:bg-[var(--bg-hover)]">
      <Terminal className="h-3.5 w-3.5 shrink-0" />
      {!compact && t('oci.clientSetup')}
    </Link>;
  }
  const path = '/repository/' + encodeURIComponent(repo.name) + '/';
  const value = repo.endpointUrl || new URL(path, window.location.origin).href;
  return <span className="inline-flex min-w-0 max-w-full items-center gap-1 font-mono text-[11px] text-[var(--text-muted)]">
    {!compact && <span className="truncate" title={value}>{path}</span>}
    <CopyButton value={value} title={t('repos.colEndpoint')} />
  </span>;
}
