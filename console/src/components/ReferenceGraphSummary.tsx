import { DependencyExplorer } from './dependencies/DependencyExplorer';
import type { ReferenceGraph } from '../client/types.gen';
import { useI18n } from '../lib/i18n';

export function ReferenceGraphSummary({ graph }: { graph: ReferenceGraph }) {
  const { t } = useI18n();
  return <div className="space-y-1 text-xs leading-5 text-[var(--text-secondary)]">
    <p>{t('graph.totals', { manifests: graph.manifests, layers: graph.layers, blobs: graph.blobs, referrers: graph.referrers })}</p>
    {graph.sharedBlobs > 0 && <p>{t('graph.shared', { blobs: graph.sharedBlobs, repos: graph.sharedRepositories })}</p>}
    {graph.referrers > 0 && <p className="text-[var(--text-muted)]">{t('graph.evidence')}</p>}
    {!graph.complete && <p className="break-all text-[var(--status-warning-text)]">
      {graph.missing ? t('graph.missing', { count: graph.missing, digest: graph.firstMissing ?? '' }) : t('graph.incomplete')}
    </p>}
    {graph.topology && <DependencyExplorer graph={graph} />}
  </div>;
}
