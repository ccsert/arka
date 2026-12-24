import { Fragment, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  Code2,
  Download,
  FileClock,
  Filter,
  Globe,
  RefreshCw,
  Search,
  ShieldAlert,
  X,
} from 'lucide-react';
import { exportAuditEvents, listAuditEvents, listRepositories } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { TextInput } from '../components/ui/Input';
import { PageHeader } from '../components/ui/PageHeader';
import { SegmentedControl } from '../components/ui/SegmentedControl';
import { AppSelect, type SelectOption } from '../components/ui/Select';
import { StatusBadge } from '../components/ui/StatusBadge';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { useToast } from '../components/ui/Toast';
import { formatDate, unwrap } from '../lib/api';
import {
  AUDIT_ACTION_CATALOG,
  categoryTone,
  extractAuditSummary,
  getCategoryLabelKey,
  getResourceLabelKey,
  normalizeAuditOutcome,
  resolveActionMeta,
} from '../lib/auditCatalog';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';

const PAGE_SIZE = 100;

export function AuditsPage() {
  const { t } = useI18n();
  const toast = useToast();
  const [params] = useSearchParams();
  const [search, setSearch] = useState(() => params.get('q') ?? '');
  const [outcomeFilter, setOutcomeFilter] = useState<'all' | 'success' | 'denied' | 'failure'>('all');
  const [actorFilter, setActorFilter] = useState('');
  const [actionFilter, setActionFilter] = useState('__all__');
  const [fromDate, setFromDate] = useState('');
  const [toDate, setToDate] = useState('');
  const [showMoreFilters, setShowMoreFilters] = useState(false);
  const [cursors, setCursors] = useState<string[]>([]);
  const cursor = cursors[cursors.length - 1];
  const offset = cursors.length * PAGE_SIZE;
  const [expandedId, setExpandedId] = useState('');
  const [rawJsonOpenId, setRawJsonOpenId] = useState('');

  const debouncedSearch = useDebouncedValue(search.trim(), 300);
  const debouncedActor = useDebouncedValue(actorFilter.trim(), 300);

  const queryParams = {
    q: debouncedSearch || undefined,
    outcome: outcomeFilter === 'all' ? undefined : outcomeFilter,
    actor: debouncedActor || undefined,
    action: actionFilter === '__all__' ? undefined : actionFilter,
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

  const actionOptions = useMemo<SelectOption[]>(() => {
    const all: SelectOption = { value: '__all__', label: t('audits.allActions') };
    const entries = AUDIT_ACTION_CATALOG.map((item) => ({
      value: item.action,
      label: t(item.labelKey),
      description: `${t(getCategoryLabelKey(item.category))} · ${item.action}`,
    }));
    return [all, ...entries];
  }, [t]);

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

  const extraFilterCount = [
    actorFilter.trim() !== '',
    actionFilter !== '__all__',
    fromDate.trim() !== '',
    toDate.trim() !== '',
  ].filter(Boolean).length;
  const hasFilters = search.trim() !== '' || outcomeFilter !== 'all' || extraFilterCount > 0;

  const clearFilters = () => {
    setSearch('');
    setOutcomeFilter('all');
    setActorFilter('');
    setActionFilter('__all__');
    setFromDate('');
    setToDate('');
    setCursors([]);
  };

  return (
    <div>
      <PageHeader
        title={t('audits.title')}
        subtitle={t('audits.subtitle')}
        actions={
          <>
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
              <RefreshCw className={`h-3.5 w-3.5 ${audits.isFetching ? 'motion-safe:animate-spin' : ''}`} />
              {t('common.refresh')}
            </Button>
          </>
        }
      />

      {/* Filter & Pagination Toolbar */}
      <div className="lin-toolbar space-y-2.5">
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

            <SegmentedControl
              value={outcomeFilter}
              onChange={(val) => {
                setOutcomeFilter(val);
                setCursors([]);
              }}
              options={[
                { value: 'all', label: t('audits.allOutcomes') },
                { value: 'success', label: t('audits.outcomeSuccess'), dotColor: 'var(--status-success-base)' },
                { value: 'denied', label: t('audits.outcomeDenied'), dotColor: 'var(--status-warning-base)' },
                { value: 'failure', label: t('audits.outcomeFailed'), dotColor: 'var(--status-danger-base)' },
              ]}
            />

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
                  onClick={() => {
                    const next = audits.data?.nextCursor;
                    if (next) setCursors([...cursors, next]);
                  }}
                >
                  {t('search.next')}
                </Button>
              </>
            )}
          </div>
        </div>

        {showMoreFilters && (
          <div className="grid grid-cols-1 gap-2.5 pt-1 sm:grid-cols-2 lg:grid-cols-4">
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
            <AppSelect
              label={t('audits.filterAction')}
              value={actionFilter}
              onValueChange={(val) => {
                setActionFilter(val);
                setCursors([]);
              }}
              searchable
              options={actionOptions}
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
          <table className="w-full text-left text-[13px] max-md:block">
            <thead
              className="sticky top-0 z-10 border-b max-md:sr-only text-[11px] font-medium uppercase tracking-wider backdrop-blur-xs"
              style={{
                backgroundColor: 'var(--bg-sticky)',
                borderColor: 'var(--border-subtle)',
                color: 'var(--text-muted)',
              }}
            >
              <tr>
                <th className="w-9 whitespace-nowrap py-2.5 pl-4 pr-1 xl:w-10 xl:pl-6" />
                <th className="whitespace-nowrap px-2.5 py-2.5 xl:px-3">{t('audits.colTime')}</th>
                <th className="whitespace-nowrap px-2.5 py-2.5 xl:px-3">{t('audits.colActor')}</th>
                <th className="whitespace-nowrap px-2.5 py-2.5 xl:px-3">{t('audits.colAction')}</th>
                <th className="whitespace-nowrap px-2.5 py-2.5 xl:px-3">{t('audits.colTargetSummary')}</th>
                <th className="whitespace-nowrap py-2.5 pl-2.5 pr-4 xl:px-3">{t('audits.colOutcome')}</th>
                <th className="hidden whitespace-nowrap py-2.5 pl-3 pr-6 text-right xl:table-cell">
                  {t('audits.colRequestId')}
                </th>
              </tr>
            </thead>
            <tbody className="divide-y max-md:block" style={{ borderColor: 'var(--border-subtle)' }}>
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
                  const meta = resolveActionMeta(ev.action);
                  const actionLabel = meta.labelKey ? t(meta.labelKey) : meta.fallbackLabel;
                  const categoryLabel = t(getCategoryLabelKey(meta.category));
                  const resourceLabelKey = getResourceLabelKey(ev.resourceType);
                  const resourceTypeLabel = resourceLabelKey ? t(resourceLabelKey) : ev.resourceType;
                  const outcome = normalizeAuditOutcome(ev.outcome);
                  const view = extractAuditSummary(ev, { t, repoById });
                  const linkedRepo =
                    ev.resourceType === 'repository' && ev.resourceId
                      ? repoById.get(ev.resourceId)
                      : undefined;
                  const showRaw = rawJsonOpenId === ev.id;
                  const rawJson = JSON.stringify(ev.detail ?? {}, null, 2);

                  return (
                    <Fragment key={ev.id}>
                      <tr
                        className="lin-row cursor-pointer max-md:grid max-md:grid-cols-[auto_minmax(0,1fr)_auto] max-md:items-center max-md:gap-x-2 max-md:gap-y-1 max-md:px-4 max-md:py-3 max-md:[&>td]:p-0"
                        style={{
                          borderColor: 'var(--border-subtle)',
                          backgroundColor: expanded ? 'var(--bg-hover)' : undefined,
                        }}
                        onClick={() => setExpandedId(expanded ? '' : ev.id)}
                      >
                        <td className="py-2.5 pl-4 pr-1 align-top xl:pl-6" style={{ color: 'var(--text-muted)' }}>
                          <button
                            type="button"
                            aria-expanded={expanded}
                            aria-label={t('audits.detailTitle') + ' · ' + actionLabel}
                            className="inline-flex h-6 w-6 cursor-pointer items-center justify-center rounded-md text-[var(--text-muted)] transition-colors hover:bg-[var(--bg-hover)] hover:text-[var(--text-primary)]"
                          >
                            {expanded ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                          </button>
                        </td>
                        <td
                          className="tabular-nums whitespace-nowrap px-2.5 py-3 align-top text-xs xl:px-3 max-md:col-start-2 max-md:row-start-3"
                          style={{ color: 'var(--text-muted)' }}
                        >
                          {formatDate(ev.createdAt)}
                        </td>
                        <td className="whitespace-nowrap px-2.5 py-3 align-top xl:px-3 max-md:col-span-2 max-md:col-start-2 max-md:row-start-2 max-md:whitespace-normal max-md:break-all">
                          <div className="flex items-center gap-1.5">
                            <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                              {ev.actor || '—'}
                            </span>
                            {view.authMethod && (
                              <span
                                className="rounded border px-1 py-0.25 text-[10px] font-medium"
                                style={{
                                  borderColor: 'var(--border-subtle)',
                                  backgroundColor: 'var(--bg-subtle)',
                                  color: 'var(--text-muted)',
                                }}
                              >
                                {view.authMethod}
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="min-w-0 max-w-44 px-2.5 py-3 align-top xl:max-w-none xl:px-3 max-md:col-start-2 max-md:row-start-1 max-md:max-w-full max-md:break-words" title={ev.action}>
                          <div className="flex flex-wrap items-center gap-1.5 xl:gap-2">
                            <StatusBadge tone={categoryTone(meta.category)} dot={false}>
                              {categoryLabel}
                            </StatusBadge>
                            <span className="font-medium" style={{ color: 'var(--text-primary)' }}>
                              {actionLabel}
                            </span>
                            {meta.risk === 'critical' && (
                              <ShieldAlert
                                className="h-3.5 w-3.5 shrink-0"
                                style={{ color: 'var(--status-danger-text)' }}
                                aria-label={t('audits.riskCritical')}
                              />
                            )}
                          </div>
                        </td>
                        <td
                          className="min-w-0 max-w-40 px-2.5 py-3 align-top xl:max-w-60 xl:px-3 2xl:max-w-md max-md:col-span-2 max-md:col-start-2 max-md:row-start-4 max-md:max-w-full"
                          style={{ color: 'var(--text-secondary)' }}
                          onClick={(e) => e.stopPropagation()}
                        >
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span
                              className="shrink-0 rounded border px-1.5 py-0.25 text-[10px] font-medium"
                              style={{
                                borderColor: 'var(--border-subtle)',
                                backgroundColor: 'var(--bg-subtle)',
                                color: 'var(--text-muted)',
                              }}
                            >
                              {resourceTypeLabel}
                            </span>
                            {linkedRepo ? (
                              <Link
                                to={`/repositories/${linkedRepo.id}`}
                                className="truncate font-medium hover:underline"
                                style={{ color: 'var(--text-primary)' }}
                              >
                                {linkedRepo.name}
                              </Link>
                            ) : (
                              <span
                                className="truncate font-medium"
                                style={{ color: 'var(--text-primary)' }}
                                title={`${ev.resourceType}:${ev.resourceId}`}
                              >
                                {view.resourceName}
                              </span>
                            )}
                          </div>
                          {view.summary && (
                            <p
                              className="mt-0.5 truncate text-xs"
                              style={{ color: 'var(--text-muted)' }}
                              title={view.summary}
                            >
                              {view.summary}
                            </p>
                          )}
                        </td>
                        <td className="whitespace-nowrap py-3 pl-2.5 pr-4 align-top xl:px-3 max-md:col-start-3 max-md:row-start-1">
                          <StatusBadge tone={outcome.tone} variant="dot">
                            {t(outcome.labelKey)}
                          </StatusBadge>
                        </td>
                        <td
                          className="hidden whitespace-nowrap py-3 pl-3 pr-6 text-right align-top font-mono text-[11px] xl:table-cell"
                          style={{ color: 'var(--text-muted)' }}
                          onClick={(e) => e.stopPropagation()}
                        >
                          {ev.requestId ? (
                            <span className="inline-flex items-center gap-1" title={ev.requestId}>
                              <span>{ev.requestId.slice(0, 10)}</span>
                              <CopyButton value={ev.requestId} />
                            </span>
                          ) : (
                            '—'
                          )}
                        </td>
                      </tr>

                      {expanded && (
                        <tr className="max-md:block"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: 'var(--bg-subtle)',
                          }}
                        >
                          <td colSpan={7} className="px-6 py-4 max-md:block max-md:px-4">
                            <div className="space-y-3">
                              {/* Metadata summary strip */}
                              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
                                <MetaTile label={t('audits.metaActionCode')} value={ev.action} mono copyable />
                                <MetaTile
                                  label={t('audits.metaResourceId')}
                                  value={`${ev.resourceType}:${ev.resourceId || 'global'}`}
                                  mono
                                  copyable
                                />
                                <MetaTile
                                  label={t('audits.metaClientIp')}
                                  value={view.clientIp || '—'}
                                  icon={<Globe className="h-3 w-3" />}
                                  mono={Boolean(view.clientIp)}
                                />
                                <MetaTile
                                  label={t('audits.colRequestId')}
                                  value={ev.requestId || '—'}
                                  mono={Boolean(ev.requestId)}
                                  copyable={Boolean(ev.requestId)}
                                />
                              </div>

                              {/* Structured detail facts */}
                              {view.facts.length > 0 && (
                                <div
                                  className="rounded-lg border p-3.5"
                                  style={{
                                    backgroundColor: 'var(--bg-surface)',
                                    borderColor: 'var(--border-subtle)',
                                  }}
                                >
                                  <div
                                    className="mb-2 text-[11px] font-semibold uppercase tracking-wider"
                                    style={{ color: 'var(--text-muted)' }}
                                  >
                                    {t('audits.structuredDetails')}
                                  </div>
                                  <dl className="grid grid-cols-1 gap-x-6 gap-y-2 text-xs sm:grid-cols-2 lg:grid-cols-3">
                                    {view.facts.map((fact) => (
                                      <div key={fact.label} className="min-w-0">
                                        <dt className="text-[11px]" style={{ color: 'var(--text-muted)' }}>
                                          {fact.label}
                                        </dt>
                                        <dd
                                          className={`mt-0.5 break-all font-medium ${fact.mono ? 'font-mono text-[11px]' : ''}`}
                                          style={{ color: 'var(--text-primary)' }}
                                        >
                                          {fact.value}
                                        </dd>
                                      </div>
                                    ))}
                                  </dl>
                                </div>
                              )}

                              {/* Collapsible raw JSON */}
                              <div className="flex items-center gap-2">
                                <Button
                                  size="sm"
                                  variant="ghost"
                                  onClick={() => setRawJsonOpenId(showRaw ? '' : ev.id)}
                                >
                                  <Code2 className="h-3.5 w-3.5" />
                                  {showRaw ? t('audits.hideRawJson') : t('audits.showRawJson')}
                                </Button>
                                <CopyButton value={rawJson} label={t('audits.copyJson')} />
                              </div>
                              {showRaw && (
                                <pre
                                  className="max-h-60 overflow-auto rounded-md border p-3 font-mono text-[11px]"
                                  style={{
                                    backgroundColor: 'var(--bg-code)',
                                    borderColor: 'var(--border-subtle)',
                                    color: 'var(--text-code)',
                                  }}
                                >
                                  {rawJson}
                                </pre>
                              )}
                            </div>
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

function MetaTile({
  label,
  value,
  mono,
  copyable,
  icon,
}: {
  label: string;
  value: string;
  mono?: boolean;
  copyable?: boolean;
  icon?: React.ReactNode;
}) {
  return (
    <div
      className="min-w-0 rounded-md border px-3 py-2"
      style={{
        backgroundColor: 'var(--bg-surface)',
        borderColor: 'var(--border-subtle)',
      }}
    >
      <div className="flex items-center gap-1 text-[10px] font-medium uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
        {icon}
        <span>{label}</span>
      </div>
      <div className="mt-0.5 flex items-center justify-between gap-1.5">
        <span
          className={`truncate text-xs ${mono ? 'font-mono' : 'font-medium'}`}
          style={{ color: 'var(--text-primary)' }}
          title={value}
        >
          {value}
        </span>
        {copyable && value !== '—' && <CopyButton value={value} />}
      </div>
    </div>
  );
}
