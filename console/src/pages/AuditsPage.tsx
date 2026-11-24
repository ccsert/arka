import { useQuery } from '@tanstack/react-query';
import { listAuditEvents } from '../client/sdk.gen';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

export function AuditsPage() {
  const { t } = useI18n();
  const audits = useQuery({
    queryKey: ['audits'],
    queryFn: async () => unwrap(await listAuditEvents({ query: { limit: 100 } })),
  });

  return (
    <div>
      <div className="border-b px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('audits.title')}
        </h1>
        <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('audits.subtitle')}
        </p>
      </div>

      <table className="w-full text-left text-xs">
        <thead
          className="border-b text-[11px] font-medium uppercase tracking-wider"
          style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
        >
          <tr>
            <th className="px-6 py-2.5">Time</th>
            <th className="px-4 py-2.5">Actor</th>
            <th className="px-4 py-2.5">Action</th>
            <th className="px-4 py-2.5">Resource</th>
            <th className="px-4 py-2.5">Outcome</th>
            <th className="px-6 py-2.5">Request ID</th>
          </tr>
        </thead>
        <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
          {(audits.data?.items ?? []).map((ev) => (
            <tr key={ev.id} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
              <td className="tabular-nums px-6 py-2.5" style={{ color: 'var(--text-muted)' }}>
                {formatDate(ev.createdAt)}
              </td>
              <td className="px-4 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                {ev.actor}
              </td>
              <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--accent-text)' }}>
                {ev.action}
              </td>
              <td className="px-4 py-2.5 font-mono" style={{ color: 'var(--text-secondary)' }}>
                {ev.resourceType}:{ev.resourceId.slice(0, 8)}
              </td>
              <td className="px-4 py-2.5">
                <span className="inline-flex items-center gap-1.5">
                  <span
                    className="h-1.5 w-1.5 rounded-full"
                    style={{ backgroundColor: ev.outcome === 'success' || ev.outcome === 'completed' ? '#10b981' : '#f59e0b' }}
                  />
                  <span style={{ color: 'var(--text-secondary)' }}>{ev.outcome}</span>
                </span>
              </td>
              <td className="px-6 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                {ev.requestId || '—'}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
