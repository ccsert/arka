import { ReferenceGraphSummary } from './ReferenceGraphSummary';
import { Link } from 'react-router-dom';
import type { AssetDeleteImpact } from '../client/types.gen';
import { formatBytes } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function AssetDeleteSummary({ impact }: { impact: AssetDeleteImpact }) {
  const { t } = useI18n();
  return <div className="space-y-2 text-xs leading-5">
    <p className="font-medium">{impact.recoveryDays
      ? t('recovery.manualHint', { days: impact.recoveryDays })
      : t('recovery.permanent')}</p>
    <p><code title={impact.sha256}>{impact.sha256.slice(0, 16)}…</code> · {formatBytes(impact.sizeBytes)}</p>
    {impact.detailed ? <>
      {impact.dependencies && <ReferenceGraphSummary graph={impact.dependencies} />}
      {impact.recoveryDays && impact.dependencies && !impact.dependencies.complete
        ? <p className="text-[var(--status-warning-text)]">{t('graph.warning')}</p> : null}
      {impact.held && <p className="text-[var(--status-warning-text)]">{t('impact.held')}</p>}
      <p className="font-medium">{t('impact.count', { count: impact.total })}</p>
      <div className="max-h-32 overflow-auto">
        {impact.items.map((item) => <div className="flex justify-between gap-2" key={item.buildId + item.kind}>
          <Link className="break-all text-[var(--accent-text)] hover:underline" to={'/builds?buildId=' + item.buildId}
            target="_blank" rel="noopener noreferrer">{item.name} · {item.number}</Link>
          <span className="shrink-0 text-[var(--text-secondary)]">{t(`impact.${item.kind}`)}</span>
        </div>)}
        {impact.items.length < impact.total && <p>{t('impact.truncated')}</p>}
      </div>
      <p>{t('impact.related', { paths: impact.otherPaths, siblings: impact.siblings })}</p>
      {impact.namedReferences > 0 && <p>{t('impact.tags', { count: impact.namedReferences })}</p>}
      {impact.relatedPaths.length > 0 && <div className="max-h-24 overflow-auto break-all font-mono text-[var(--text-secondary)]">
        {impact.relatedPaths.map((path) => <p key={path}>{path}</p>)}
      </div>}
      {!!impact.sharedRepositories && <div className="space-y-1">
        <p>{t('impact.shared', { repos: impact.sharedRepositories, paths: impact.sharedPaths ?? 0 })}</p>
        <p className="break-all font-mono text-[var(--text-secondary)]">{impact.sharedRepositoryNames?.join(' · ')}</p>
      </div>}
      <p className="text-[var(--text-muted)]">{t('impact.scope')}</p>
    </> : <p>{t('impact.limited')}</p>}
  </div>;
}
