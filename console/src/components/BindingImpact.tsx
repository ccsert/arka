import type { Repository, RetentionBindingImpact } from '../client/types.gen';
import { formatBytes } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function BindingImpact({ rows, repos }: { rows: RetentionBindingImpact[]; repos: Repository[] }) {
  const { t } = useI18n();
  const names = new Map(repos.map((r) => [r.id, r.name]));
  const ready = rows.filter((row) => row.status === 'ready');
  const sum = (field: 'added' | 'removed' | 'bytes') => ready.reduce((total, row) => total + row[field], 0);
  return <div className="space-y-2 text-xs" role="status">
    <p className="font-medium tabular-nums">{t('impact.summary', {
      ready: ready.length, total: rows.length, added: sum('added'), removed: sum('removed'), bytes: formatBytes(sum('bytes')),
    })}</p>
    <div className="max-h-60 divide-y divide-[var(--border-subtle)] overflow-auto border-y border-[var(--border-subtle)]">
      {rows.map((row) => <div key={row.repoId} className="space-y-1.5 py-2.5">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <span className="break-all font-medium">{names.get(row.repoId) ?? row.repoId}</span>
          {row.status === 'ready'
            ? <span className="tabular-nums">{t('impact.files', { before: row.before, after: row.after })} · {formatBytes(row.bytes)}</span>
            : <span className="text-[var(--status-warning-text)]">{t(`impact.${row.status}`)}</span>}
        </div>
        {row.status === 'ready' && <>
          <p className="text-[var(--text-secondary)]">
            {t('impact.delta', { added: row.added, removed: row.removed })}
            {row.guarded > 0 && <> · {t('guard.count', { count: row.guarded })}</>}
          </p>
          {row.pausesSchedule && <p className="text-[var(--status-warning-text)]">{t('impact.pause')}</p>}
          {row.addedSample?.map((path) => <p key={path} className="break-all font-mono text-[var(--status-warning-text)]">+ {path}</p>)}
          {row.removedSample?.map((path) => <p key={path} className="break-all font-mono text-[var(--text-secondary)]">− {path}</p>)}
        </>}
      </div>)}
    </div>
    <p className="leading-5 text-[var(--text-muted)]">{t('impact.hint')}</p>
  </div>;
}
