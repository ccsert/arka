import { useQuery } from '@tanstack/react-query';
import { Layers, RefreshCw, Terminal } from 'lucide-react';
import { getNexus3CompatStatus } from '../client/sdk.gen';
import { Button } from './ui/Button';
import { CopyButton } from './ui/CopyButton';
import { StatusBadge, type StatusTone } from './ui/StatusBadge';
import { unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';
import { canViewNexus3Compat, getNexus3CompatRouteKey } from '../lib/m3Payloads';

function methodTone(method: string): StatusTone {
  switch (method.toUpperCase()) {
    case 'GET':
      return 'info';
    case 'POST':
      return 'success';
    case 'DELETE':
      return 'danger';
    case 'PUT':
    case 'PATCH':
      return 'warning';
    default:
      return 'neutral';
  }
}

export function Nexus3CompatCard() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const isAdmin = canViewNexus3Compat(principal);

  const compatQuery = useQuery({
    queryKey: ['platform', 'compat', 'nexus3'],
    enabled: isAdmin,
    queryFn: async () => unwrap(await getNexus3CompatStatus()),
  });

  if (!isAdmin) {
    return null;
  }

  const enabled = Boolean(compatQuery.data?.enabled);
  const routes = compatQuery.data?.routes ?? [];

  return (
    <section
      className="px-6 py-5"
      style={{ borderColor: 'var(--border-subtle)' }}
      data-testid="nexus3-compat-card"
    >
      <div className="mb-3 flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <Layers className="h-4 w-4 shrink-0" style={{ color: 'var(--accent)' }} />
            <h2 className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
              {t('compat.title')}
            </h2>
            {compatQuery.data && (
              <StatusBadge tone={enabled ? 'success' : 'neutral'}>
                {enabled ? t('compat.enabledBadge') : t('compat.disabledBadge')}
              </StatusBadge>
            )}
          </div>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('compat.subtitle')}
          </p>
        </div>

        <Button
          size="sm"
          variant="ghost"
          aria-label={t('common.refresh')}
          title={t('common.refresh')}
          onClick={() => void compatQuery.refetch()}
        >
          <RefreshCw className={`h-3.5 w-3.5 ${compatQuery.isFetching ? 'motion-safe:animate-spin' : ''}`} />
        </Button>
      </div>

      <div
        className="mb-3 rounded-md border px-3.5 py-2.5 text-xs leading-relaxed"
        style={{
          borderColor: 'var(--border-subtle)',
          backgroundColor: 'var(--bg-subtle)',
          color: 'var(--text-secondary)',
        }}
      >
        {t('compat.envNote')}
      </div>

      {compatQuery.isLoading ? (
        <div className="py-4 text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('common.loading')}
        </div>
      ) : compatQuery.isError ? (
        <div
          className="rounded-md border px-3.5 py-2.5 text-xs"
          style={{
            backgroundColor: 'var(--status-danger-bg)',
            borderColor: 'var(--status-danger-border)',
            color: 'var(--status-danger-text)',
          }}
        >
          {compatQuery.error.message}
        </div>
      ) : enabled ? (
        <div
          className="overflow-hidden rounded-lg border"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
        >
          <div
            className="flex items-center justify-between border-b px-4 py-2 text-xs font-medium"
            style={{
              backgroundColor: 'var(--bg-subtle)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-secondary)',
            }}
          >
            <span className="tabular-nums">{t('compat.routesHeader', { count: routes.length })}</span>
            <span className="font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
              ARKA_NEXUS3_COMPAT_ENABLED=true
            </span>
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead
                className="border-b text-[11px] font-medium uppercase tracking-wider"
                style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
              >
                <tr>
                  <th className="w-28 whitespace-nowrap px-4 py-2">{t('compat.colMethod')}</th>
                  <th className="px-4 py-2">{t('compat.colPath')}</th>
                  <th className="w-20 whitespace-nowrap px-4 py-2 text-right">{t('compat.colAction')}</th>
                </tr>
              </thead>
              <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                {routes.map((route) => (
                  <tr
                    key={getNexus3CompatRouteKey(route)}
                    className="lin-row"
                    style={{ borderColor: 'var(--border-subtle)' }}
                  >
                    <td className="whitespace-nowrap px-4 py-2">
                      <StatusBadge tone={methodTone(route.method)} dot={false} className="font-mono text-[10px]">
                        {route.method}
                      </StatusBadge>
                    </td>
                    <td className="px-4 py-2 font-mono text-[12px]" style={{ color: 'var(--text-primary)' }}>
                      {route.path}
                    </td>
                    <td className="whitespace-nowrap px-4 py-2 text-right">
                      <CopyButton value={route.path} title={t('compat.copyPath')} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      ) : (
        <div
          className="rounded-lg border p-4"
          style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-surface)' }}
        >
          <div className="flex items-center gap-2 text-xs font-medium" style={{ color: 'var(--text-primary)' }}>
            <Terminal className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
            <span>{t('compat.disabledTitle')}</span>
          </div>
          <p className="mt-1 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('compat.disabledHint')}
          </p>
          <div
            className="mt-2.5 flex items-center justify-between gap-2 rounded-md border px-3 py-2 font-mono text-xs"
            style={{
              backgroundColor: 'var(--bg-code)',
              borderColor: 'var(--border-subtle)',
              color: 'var(--text-code)',
            }}
          >
            <code className="truncate">ARKA_NEXUS3_COMPAT_ENABLED=true</code>
            <CopyButton value="ARKA_NEXUS3_COMPAT_ENABLED=true" />
          </div>
        </div>
      )}
    </section>
  );
}
