import { Fragment, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ChevronDown, ChevronRight, RefreshCw, Search, X } from 'lucide-react';
import { listAuditEvents } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { TextInput } from '../components/ui/Input';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';

const PAGE_SIZE = 100;

export function AuditsPage() {
  const { t } = useI18n();
  const [search, setSearch] = useState('');
  const [outcomeFilter, setOutcomeFilter] = useState<'all' | 'success' | 'denied' | 'failed'>('all');
  const [offset, setOffset] = useState(0);
  const [expandedId, setExpandedId] = useState('');

  const audits = useQuery({
    queryKey: ['audits', offset],
    queryFn: async () => unwrap(await listAuditEvents({ query: { limit: PAGE_SIZE, offset } })),
  });

  const allItems = audits.data?.items ?? [];
  const total = audits.data?.total ?? allItems.length;

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allItems.filter((ev) => {
      if (outcomeFilter !== 'all' && ev.outcome !== outcomeFilter) return false;
      if (!q) return true;
      return (
        ev.actor.toLowerCase().includes(q) ||
        ev.action.toLowerCase().includes(q) ||
        ev.resourceType.toLowerCase().includes(q) ||
        (ev.resourceId ?? '').toLowerCase().includes(q) ||
        (ev.requestId ?? '').toLowerCase().includes(q)
      );
    });
  }, [allItems, search, outcomeFilter]);

  const outcomeDot = (outcome: string) =>
    outcome === 'success' ? '#10b981' : outcome === 'denied' ? '#f59e0b' : '#f43f5e';

  const hasFilters = search.trim() !== '' || outcomeFilter !== 'all';

  return (
    <div>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
            {t('audits.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('audits.subtitle')}
          </p>
        </div>

        <Button size="sm" variant="secondary" onClick={() => void audits.refetch()}>
          <RefreshCw className={`h-3.5 w-3.5 ${audits.isFetching ? 'animate-spin' : ''}`} />
          {t('common.refresh')}
        </Button>
      </div>

      {/* Filter & Pagination Toolbar */}
      <div
        className="flex flex-wrap items-center justify-between gap-2.5 border-b px-6 py-2.5"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="flex flex-wrap items-center gap-2">
          <TextInput
            value={search}
            onChange={setSearch}
            clearable
            placeholder={t('audits.searchPlaceholder')}
            leftIcon={<Search className="h-3.5 w-3.5" />}
            className="w-64 sm:w-72"
          />

          <div
            className="inline-flex rounded-md border p-0.5"
            style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
          >
            {(
              [
                { value: 'all', label: t('audits.allOutcomes') },
                { value: 'success', label: t('audits.outcomeSuccess') },
                { value: 'denied', label: t('audits.outcomeDenied') },
                { value: 'failed', label: t('audits.outcomeFailed') },
              ] as const
            ).map((opt) => {
              const active = outcomeFilter === opt.value;
              return (
                <button
                  key={opt.value}
                  type="button"
                  onClick={() => setOutcomeFilter(opt.value)}
                  className="inline-flex h-6.5 cursor-pointer items-center gap-1.5 rounded px-2 text-xs font-medium transition-colors"
                  style={{
                    backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                    color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                  }}
                >
                  {opt.value !== 'all' && (
                    <span className="h-1.5 w-1.5 rounded-full" style={{ backgroundColor: outcomeDot(opt.value) }} />
                  )}
                  <span>{opt.label}</span>
                </button>
              );
            })}
          </div>

          {hasFilters && (
            <Button
              size="sm"
              variant="ghost"
              onClick={() => {
                setSearch('');
                setOutcomeFilter('all');
              }}
            >
              <X className="h-3 w-3" />
              {t('common.clearFilters')}
            </Button>
          )}
        </div>

        <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
          <span className="tabular-nums">
            {total > 0 ? `${offset + 1}–${Math.min(offset + PAGE_SIZE, total)} / ${total}` : '0'}
          </span>
          {total > PAGE_SIZE && (
            <>
              <Button
                size="sm"
                variant="secondary"
                disabled={offset === 0}
                onClick={() => setOffset((o) => Math.max(0, o - PAGE_SIZE))}
              >
                {t('search.prev')}
              </Button>
              <Button
                size="sm"
                variant="secondary"
                disabled={offset + PAGE_SIZE >= total}
                onClick={() => setOffset((o) => o + PAGE_SIZE)}
              >
                {t('search.next')}
              </Button>
            </>
          )}
        </div>
      </div>

      {/* Audit table */}
      <div className="overflow-x-auto">
        <table className="w-full text-left text-xs">
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="w-8 px-4 py-2.5" />
              <th className="px-2 py-2.5">{t('audits.colTime')}</th>
              <th className="px-4 py-2.5">{t('audits.colActor')}</th>
              <th className="px-4 py-2.5">{t('audits.colAction')}</th>
              <th className="px-4 py-2.5">{t('audits.colResource')}</th>
              <th className="px-4 py-2.5">{t('audits.colOutcome')}</th>
              <th className="px-6 py-2.5">{t('audits.colRequestId')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {filtered.length === 0 ? (
              <tr>
                <td colSpan={7} className="px-6 py-12 text-center" style={{ color: 'var(--text-muted)' }}>
                  {audits.isLoading ? t('common.loading') : t('audits.empty')}
                </td>
              </tr>
            ) : (
              filtered.map((ev) => {
                const expanded = expandedId === ev.id;
                const resourceFull = `${ev.resourceType}:${ev.resourceId}`;
                return (
                  <Fragment key={ev.id}>
                    <tr
                      className="lin-row cursor-pointer"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: expanded ? 'var(--bg-hover)' : undefined,
                      }}
                      onClick={() => setExpandedId(expanded ? '' : ev.id)}
                    >
                      <td className="px-4 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {expanded ? (
                          <ChevronDown className="h-3.5 w-3.5" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5" />
                        )}
                      </td>
                      <td className="tabular-nums whitespace-nowrap px-2 py-2.5" style={{ color: 'var(--text-muted)' }}>
                        {formatDate(ev.createdAt)}
                      </td>
                      <td className="whitespace-nowrap px-4 py-2.5 font-medium" style={{ color: 'var(--text-primary)' }}>
                        {ev.actor}
                      </td>
                      <td className="whitespace-nowrap px-4 py-2.5 font-mono" style={{ color: 'var(--accent-text)' }}>
                        {ev.action}
                      </td>
                      <td
                        className="max-w-xs px-4 py-2.5 font-mono"
                        style={{ color: 'var(--text-secondary)' }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <span className="inline-flex max-w-full items-center gap-1">
                          <span className="truncate" title={resourceFull}>
                            {ev.resourceType}:{ev.resourceId?.slice(0, 28)}
                          </span>
                          {ev.resourceId && <CopyButton value={ev.resourceId} />}
                        </span>
                      </td>
                      <td className="whitespace-nowrap px-4 py-2.5">
                        <span className="inline-flex items-center gap-1.5" style={{ color: 'var(--text-secondary)' }}>
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{ backgroundColor: outcomeDot(ev.outcome) }}
                          />
                          {ev.outcome}
                        </span>
                      </td>
                      <td
                        className="whitespace-nowrap px-6 py-2.5 font-mono text-[11px]"
                        style={{ color: 'var(--text-muted)' }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        {ev.requestId ? (
                          <span className="inline-flex items-center gap-1" title={ev.requestId}>
                            <span>{ev.requestId.slice(0, 12)}</span>
                            <CopyButton value={ev.requestId} />
                          </span>
                        ) : (
                          '—'
                        )}
                      </td>
                    </tr>

                    {expanded && (
                      <tr style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}>
                        <td colSpan={7} className="px-6 py-3.5">
                          <div className="mb-1.5 flex items-center justify-between text-[11px]" style={{ color: 'var(--text-secondary)' }}>
                            <span className="font-medium">{t('audits.detailTitle')}</span>
                            <span className="font-mono" style={{ color: 'var(--text-muted)' }}>
                              {resourceFull}
                            </span>
                          </div>
                          <pre
                            className="max-h-56 overflow-auto rounded-md border p-2.5 font-mono text-[11px]"
                            style={{
                              backgroundColor: 'var(--bg-code)',
                              borderColor: 'var(--border-subtle)',
                              color: 'var(--text-code)',
                            }}
                          >
                            {JSON.stringify(ev.detail ?? {}, null, 2)}
                          </pre>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}
