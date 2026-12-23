import { useMutation, useQuery } from '@tanstack/react-query';
import { Activity, RefreshCw } from 'lucide-react';
import { checkProxyUpstream, getProxyDiagnostics } from '../../client/sdk.gen';
import type { ProxyObservation } from '../../client/types.gen';
import { Button } from '../../components/ui/Button';
import { ErrorState } from '../../components/ui/ErrorState';
import { formatDate, unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import { repositorySection } from './RepositoryPanel';

function Observation({ label, value }: { label: string; value: ProxyObservation }) {
  const { t } = useI18n();
  return <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-xs">
    <span className="font-medium">{label}</span>
    <span className={value.reason ? 'text-[var(--status-warning-text)]' : 'text-[var(--status-success-text)]'}>
      {value.status > 0 && t('diagnostics.http', { code: value.status }) + ' · '}
      {value.reason ? t(`diagnostics.reason.${value.reason}`) : t('diagnostics.ok')}
    </span>
    <span className="tabular-nums text-[var(--text-muted)]">{t('diagnostics.latency', { n: value.durationMs })} · {formatDate(value.at)}</span>
  </div>;
}

export function ProxyDiagnostics({ id }: { id: string }) {
  const { t } = useI18n();
  const query = useQuery({
    queryKey: ['repository', id, 'proxy-diagnostics'], staleTime: 0,
    queryFn: async ({ signal }) => unwrap(await getProxyDiagnostics({ path: { id }, signal })),
  });
  const check = useMutation({
    mutationFn: async () => unwrap(await checkProxyUpstream({ path: { id } })),
  });
  const stats = query.data;
  const denominator = stats ? stats.hits + stats.misses + stats.missing : 0;
  return <section className={repositorySection}>
    <div className="flex flex-wrap items-center gap-2">
      <h3 className="mr-auto flex items-center gap-2 text-[13px] font-semibold">
        <Activity className="size-4 text-[var(--text-muted)]" />{t('diagnostics.title')}
      </h3>
      <Button size="sm" variant="ghost" disabled={query.isFetching} onClick={() => void query.refetch()}>
        <RefreshCw className="size-3.5" />{t('common.refresh')}
      </Button>
      <Button size="sm" variant="secondary" disabled={check.isPending} onClick={() => check.mutate()}>
        {t(check.isPending ? 'diagnostics.checking' : 'diagnostics.check')}
      </Button>
    </div>
    <p className="text-xs leading-5 text-[var(--text-secondary)]">{t('diagnostics.hint')}</p>
    {check.isError && <ErrorState error={check.error} compact />}
    {check.data?.probe && <Observation label={t('diagnostics.probe')} value={check.data.probe} />}
    {query.isPending && <p role="status">{t('common.loading')}</p>}
    {query.isError ? <ErrorState error={query.error} compact onRetry={() => void query.refetch()} /> :
      stats && (stats.since ? <>
        <dl className="grid grid-cols-2 gap-3 border-y border-[var(--border-subtle)] py-3 text-xs md:grid-cols-3">
          {(['ratio', 'hits', 'misses', 'missing', 'negativeHits', 'revalidated', 'stale', 'errors', 'blocked'] as const).map((key) =>
            <div key={key}>
              <dt className="text-[var(--text-muted)]">{t(`diagnostics.${key}`)}</dt>
              <dd className="mt-1 text-sm font-medium tabular-nums">{key === 'ratio'
                ? denominator ? (100 * stats.hits / denominator).toFixed(1) + '%' : '—'
                : stats[key].toLocaleString()}</dd>
            </div>)}
        </dl>
        <p className="text-xs leading-5 text-[var(--text-secondary)]">{t('diagnostics.since', { time: formatDate(stats.since) })}</p>
        {stats.last && <Observation label={t('diagnostics.last')} value={stats.last} />}
        {stats.failure && stats.failure.at !== stats.last?.at && <Observation label={t('diagnostics.failure')} value={stats.failure} />}
      </> : <p className="text-xs text-[var(--text-muted)]">{t('diagnostics.empty')}</p>)}
  </section>;
}
