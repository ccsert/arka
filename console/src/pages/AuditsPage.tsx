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
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-bold tracking-tight" style={{ color: 'var(--text-primary)' }}>
          {t('audits.title')}
        </h1>
        <p className="mt-1 text-sm" style={{ color: 'var(--text-muted)' }}>
          {t('audits.subtitle')}
        </p>
      </div>

      <div className="arka-surface overflow-hidden rounded-xl">
        <table className="w-full text-left text-xs">
          <thead
            className="border-b uppercase"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-default)',
              color: 'var(--text-muted)',
            }}
          >
            <tr>
              <th className="px-4 py-3 font-semibold">Time</th>
              <th className="px-4 py-3 font-semibold">Actor</th>
              <th className="px-4 py-3 font-semibold">Action</th>
              <th className="px-4 py-3 font-semibold">Resource</th>
              <th className="px-4 py-3 font-semibold">Outcome</th>
              <th className="px-4 py-3 font-semibold">Request ID</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-default)' }}>
            {(audits.data?.items ?? []).map((ev) => (
              <tr
                key={ev.id}
                className="transition-colors hover:bg-blue-500/5"
                style={{ borderColor: 'var(--border-default)' }}
              >
                <td className="px-4 py-3" style={{ color: 'var(--text-muted)' }}>
                  {formatDate(ev.createdAt)}
                </td>
                <td className="px-4 py-3 font-semibold" style={{ color: 'var(--text-primary)' }}>
                  {ev.actor}
                </td>
                <td className="px-4 py-3 font-mono font-medium text-blue-600 dark:text-blue-400">
                  {ev.action}
                </td>
                <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-secondary)' }}>
                  {ev.resourceType}:{ev.resourceId.slice(0, 8)}
                </td>
                <td className="px-4 py-3 font-semibold text-emerald-600 dark:text-emerald-400">
                  {ev.outcome}
                </td>
                <td className="px-4 py-3 font-mono" style={{ color: 'var(--text-muted)' }}>
                  {ev.requestId || '—'}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
