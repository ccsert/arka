import { useQuery } from '@tanstack/react-query';
import { listAuditEvents } from '../client/sdk.gen';
import { formatDate, unwrap } from '../lib/api';

export function AuditsPage() {
  const audits = useQuery({
    queryKey: ['audits'],
    queryFn: async () => unwrap(await listAuditEvents({ query: { limit: 100 } })),
  });

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight text-zinc-100">Audit Log</h1>
        <p className="mt-1 text-sm text-zinc-400">
          Immutable operational events streamed via Arka&apos;s domain EventBus.
        </p>
      </div>

      <div className="overflow-hidden rounded-lg border border-zinc-800 bg-zinc-900/40">
        <table className="w-full text-left text-xs">
          <thead className="border-b border-zinc-800 bg-zinc-900/80 uppercase text-zinc-400">
            <tr>
              <th className="px-4 py-2.5">Time</th>
              <th className="px-4 py-2.5">Actor</th>
              <th className="px-4 py-2.5">Action</th>
              <th className="px-4 py-2.5">Resource</th>
              <th className="px-4 py-2.5">Outcome</th>
              <th className="px-4 py-2.5">Request ID</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-zinc-800/70">
            {(audits.data?.items ?? []).map((ev) => (
              <tr key={ev.id}>
                <td className="px-4 py-2.5 text-zinc-500">{formatDate(ev.createdAt)}</td>
                <td className="px-4 py-2.5 font-medium text-zinc-200">{ev.actor}</td>
                <td className="px-4 py-2.5 font-mono text-indigo-300">{ev.action}</td>
                <td className="px-4 py-2.5 font-mono text-zinc-400">
                  {ev.resourceType}:{ev.resourceId.slice(0, 8)}
                </td>
                <td className="px-4 py-2.5 text-emerald-400">{ev.outcome}</td>
                <td className="px-4 py-2.5 font-mono text-zinc-500">{ev.requestId || '—'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
