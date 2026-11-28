import { Fragment, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  Download,
  FileClock,
  Filter,
  RefreshCw,
  Search,
  X,
} from 'lucide-react';
import { exportAuditEvents, listAuditEvents, listRepositories } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { StatusBadge, type StatusTone } from '../components/ui/StatusBadge';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap } from '../lib/api';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';

const PAGE_SIZE = 100;

export function AuditsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const [search, setSearch] = useState('');
  const [outcomeFilter, setOutcomeFilter] = useState<'all' | 'success' | 'denied' | 'failure'>('all');
  const [actorFilter, setActorFilter] = useState('');
  const [actionFilter, setActionFilter] = useState('');
  const [fromDate, setFromDate] = useState('');
  const [toDate, setToDate] = useState('');
  const [showMoreFilters, setShowMoreFilters] = useState(false);
  const [cursors, setCursors] = useState<string[]>([]);
  const cursor = cursors[cursors.length - 1];
  const offset = cursors.length * PAGE_SIZE;
  const [expandedId, setExpandedId] = useState('');

  const debouncedSearch = useDebouncedValue(search.trim(), 300);
  const debouncedActor = useDebouncedValue(actorFilter.trim(), 300);
  const debouncedAction = useDebouncedValue(actionFilter.trim(), 300);

  const queryParams = {
    q: debouncedSearch || undefined,
    outcome: outcomeFilter === 'all' ? undefined : outcomeFilter,
    actor: debouncedActor || undefined,
    action: debouncedAction || undefined,
    from: fromDate || undefined,
    to: toDate || undefined,
  };

  const audits = useQuery({
    queryKey: ['audits', queryParams, cursor],
    queryFn: async () => {
      const result = await listAuditEvents({ query: { ...queryParams, limit: PAGE_SIZE, cursor } });
      return { ...unwrap(result), nextCursor: result.response?.headers.get('X-Next-Cursor') ?? null };
    },
  });

  const reposQuery = useQuery({
    queryKey: ['repositories'],
    staleTime: 60_000,
    queryFn: async () => unwrap(await listRepositories()),
  });

  const repoById = useMemo(
    () => new Map((reposQuery.data?.items ?? []).map((r) => [r.id, r])),
    [reposQuery.data],
  );

  const exportMut = useMutation({
    mutationFn: async (format: 'csv' | 'json') =>
      unwrap(
        await exportAuditEvents({
          query: {
            ...queryParams,
            format,
            limit: 5000,
          },
        }),
      ),
    onSuccess: (res) => {
      const blob = new Blob([res.content], { type: res.contentType });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = res.filename;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
      toast.success(t('audits.exportSuccess', { count: res.count }));
    },
    onError: (err) => toast.apiError(err),
  });

  const items = audits.data?.items ?? [];
  const total = audits.data?.total ?? 0;

  const outcomeTone = (outcome: string): StatusTone => {
    const lower = outcome.toLowerCase();
    if (lower === 'success') return 'success';
    if (lower === 'denied') return 'warning';
    return 'danger';
  };

  const outcomeLabel = (outcome: string): string => {
    const lower = outcome.toLowerCase();
    if (lower === 'success') return t('audits.outcomeSuccess');
    if (lower === 'denied') return t('audits.outcomeDenied');
    if (lower === 'failure' || lower === 'failed') return t('audits.outcomeFailed');
    return outcome;
  };

  const extraFilterCount = [actorFilter, actionFilter, fromDate, toDate].filter((v) => v.trim() !== '').length;
  const hasFilters = search.trim() !== '' || outcomeFilter !== 'all' || extraFilterCount > 0;

  const clearFilters = () => {
    setSearch('');
    setOutcomeFilter('all');
    setActorFilter('');
    setActionFilter('');
    setFromDate('');
    setToDate('');
    setCursors([]);
  };

  return (
    <div>
      {/* Header */}
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('audits.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('audits.subtitle')}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            disabled={exportMut.isPending}
            onClick={() => exportMut.mutate('csv')}
          >
            <Download className="h-3.5 w-3.5" />
            {t('audits.exportCsv')}
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={exportMut.isPending}
            onClick={() => exportMut.mutate('json')}
          >
            <Download className="h-3.5 w-3.5" />
            {t('audits.exportJson')}
          </Button>
          <Button size="sm" variant="secondary" onClick={() => void audits.refetch()}>
            <RefreshCw className={`h-3.5 w-3.5 ${audits.isFetching ? 'animate-spin' : ''}`} />
            {t('common.refresh')}
          </Button>
        </div>
      </div>

      {/* Filter & Pagination Toolbar */}
      <div
        className="space-y-2.5 border-b px-6 py-2.5"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <div className="flex flex-wrap items-center gap-2">
            <TextInput
              value={search}
              onChange={(val) => {
                setSearch(val);
                setCursors([]);
              }}
              clearable
              placeholder={t('audits.searchPlaceholder')}
              leftIcon={<Search className="h-3.5 w-3.5" />}
              className="w-60 sm:w-72"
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
                  { value: 'failure', label: t('audits.outcomeFailed') },
                ] as const
              ).map((opt) => {
                const active = outcomeFilter === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    onClick={() => {
                      setOutcomeFilter(opt.value);
                      setCursors([]);
                    }}
                    className="inline-flex h-6.5 cursor-pointer items-center gap-1.5 rounded px-2 text-xs font-medium transition-colors"
                    style={{
                      backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                      color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                    }}
                  >
                    {opt.value !== 'all' && (
                      <span
                        className="h-1.5 w-1.5 rounded-full"
                        style={{
                          backgroundColor:
                            opt.value === 'success'
                              ? 'var(--status-success-base)'
                              : opt.value === 'denied'
                                ? 'var(--status-warning-base)'
                                : 'var(--status-danger-base)',
                        }}
                      />
                    )}
                    <span>{opt.label}</span>
                  </button>
                );
              })}
            </div>

            <Button size="sm" variant="secondary" onClick={() => setShowMoreFilters((v) => !v)}>
              <Filter className="h-3.5 w-3.5" />
              {t('audits.moreFilters')}
              {extraFilterCount > 0 && (
                <span
                  className="rounded px-1 font-mono text-[10px]"
                  style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
                >
                  {extraFilterCount}
                </span>
              )}
            </Button>

            {hasFilters && (
              <Button size="sm" variant="ghost" onClick={clearFilters}>
                <X className="h-3 w-3" />
                {t('common.clearFilters')}
              </Button>
            )}
          </div>

          <div className="flex items-center gap-2 text-xs" style={{ color: 'var(--text-muted)' }}>
            <span className="tabular-nums">
              {total > 0 ? `${offset + 1}–${offset + items.length} / ${total}` : '0'}
            </span>
            {(offset > 0 || audits.data?.nextCursor) && (
              <>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={offset === 0}
                  onClick={() => setCursors((previous) => previous.slice(0, -1))}
                >
                  {t('search.prev')}
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!audits.data?.nextCursor}
                  onClick={() => { const next = audits.data?.nextCursor; if (next) setCursors([...cursors, next]); }}
                >
                  {t('search.next')}
                </Button>
              </>
            )}
          </div>
        </div>

        {showMoreFilters && (
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
            <TextInput
              label={t('audits.filterActor')}
              value={actorFilter}
              onChange={(val) => {
                setActorFilter(val);
                setCursors([]);
              }}
              clearable
              placeholder="admin"
            />
            <TextInput
              label={t('audits.filterAction')}
              value={actionFilter}
              onChange={(val) => {
                setActionFilter(val);
                setCursors([]);
              }}
              clearable
              placeholder="repository.create"
            />
            <TextInput
              label={t('audits.filterFrom')}
              type="date"
              value={fromDate}
              onChange={(val) => {
                setFromDate(val);
                setCursors([]);
              }}
            />
            <TextInput
              label={t('audits.filterTo')}
              type="date"
              value={toDate}
              onChange={(val) => {
                setToDate(val);
                setCursors([]);
              }}
            />
          </div>
        )}
      </div>

      {/* Audit table */}
      {audits.isError ? (
        <ErrorState error={audits.error} onRetry={() => void audits.refetch()} />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="w-8 whitespace-nowrap px-4 py-2.5" />
                <th className="whitespace-nowrap px-2 py-2.5">{t('audits.colTime')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('audits.colActor')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('audits.colAction')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('audits.colResource')}</th>
                <th className="whitespace-nowrap px-4 py-2.5">{t('audits.colOutcome')}</th>
                <th className="hidden whitespace-nowrap px-6 py-2.5 md:table-cell">{t('audits.colRequestId')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {audits.isLoading ? (
                <TableSkeleton rows={6} columns={7} />
              ) : items.length === 0 ? (
                <tr>
                  <td colSpan={7}>
                    <EmptyState
                      icon={<FileClock className="h-4 w-4" />}
                      title={t('audits.empty')}
                      action={
                        hasFilters ? (
                          <Button size="sm" variant="secondary" onClick={clearFilters}>
                            {t('common.clearFilters')}
                          </Button>
                        ) : undefined
                      }
                    />
                  </td>
                </tr>
              ) : (
                items.map((ev) => {
                  const expanded = expandedId === ev.id;
                  const resourceFull = `${ev.resourceType}:${ev.resourceId}`;
                  const linkedRepo =
                    ev.resourceType === 'repository' && ev.resourceId
                      ? repoById.get(ev.resourceId)
                      : undefined;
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
                          className="max-w-xs px-4 py-2.5"
                          style={{ color: 'var(--text-secondary)' }}
                          onClick={(e) => e.stopPropagation()}
                        >
                          {linkedRepo ? (
                            <span className="inline-flex max-w-full items-center gap-1.5">
                              <Link
                                to={`/repositories/${linkedRepo.id}`}
                                className="truncate font-medium hover:underline"
                                style={{ color: 'var(--text-primary)' }}
                                title={resourceFull}
                              >
                                {linkedRepo.name}
                              </Link>
                              <span
                                className="shrink-0 rounded border px-1 py-0.25 font-mono text-[10px]"
                                style={{
                                  borderColor: 'var(--border-subtle)',
                                  backgroundColor: 'var(--bg-subtle)',
                                  color: 'var(--text-muted)',
                                }}
                              >
                                {linkedRepo.format}
                              </span>
                            </span>
                          ) : (
                            <span className="inline-flex max-w-full items-center gap-1 font-mono">
                              <span className="truncate" title={resourceFull}>
                                {ev.resourceType}:{ev.resourceId?.slice(0, 28)}
                              </span>
                              {ev.resourceId && <CopyButton value={ev.resourceId} />}
                            </span>
                          )}
                        </td>
                        <td className="whitespace-nowrap px-4 py-2.5">
                          <StatusBadge tone={outcomeTone(ev.outcome)} variant="dot">
                            {outcomeLabel(ev.outcome)}
                          </StatusBadge>
                        </td>
                        <td
                          className="hidden whitespace-nowrap px-6 py-2.5 font-mono text-[11px] md:table-cell"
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
      )}
    </div>
  );
}
