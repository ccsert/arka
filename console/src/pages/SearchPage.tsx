import { useRepositoryDirectory } from '../lib/repositoryQueries';
import { useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { Download, Filter, Hash, Plus, Search, Tag, X } from 'lucide-react';
import { listFormats, searchAssets } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { EmptyState } from '../components/ui/EmptyState';
import { ErrorState } from '../components/ui/ErrorState';
import { FormatIcon } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { AppSelect } from '../components/ui/Select';
import { TableSkeleton } from '../components/ui/TableSkeleton';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useDebouncedValue } from '../lib/hooks';
import { useI18n } from '../lib/i18n';
import { formatPropertyFilter, parsePropertyFilter } from '../lib/v11Payloads';

const PAGE_SIZE = 50;

export function SearchPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const isAuthenticated = Boolean(principal?.authenticated);
  const [searchParams, setSearchParams] = useSearchParams();

  const [q, setQ] = useState(() => searchParams.get('q') ?? '');
  const [format, setFormat] = useState(() => searchParams.get('format') || '__all__');
  const [repo, setRepo] = useState(() => searchParams.get('repo') || '__all__');
  const [sha256, setSha256] = useState(() => searchParams.get('sha256') ?? '');
  const [namespace, setNamespace] = useState(() => searchParams.get('namespace') ?? '');
  const [name, setName] = useState(() => searchParams.get('name') ?? '');
  const [version, setVersion] = useState(() => searchParams.get('version') ?? '');
  const [properties, setProperties] = useState<string[]>(() =>
    searchParams.getAll('property').filter((p) => Boolean(parsePropertyFilter(p))),
  );
  const [propDraft, setPropDraft] = useState('');
  const [propError, setPropError] = useState('');
  const [offset, setOffset] = useState(() => Math.max(0, Number(searchParams.get('offset') ?? '0') || 0));
  const [showAdvanced, setShowAdvanced] = useState(() =>
    Boolean(
      searchParams.get('repo') ||
        searchParams.get('namespace') ||
        searchParams.get('name') ||
        searchParams.get('version') ||
        searchParams.getAll('property').length > 0,
    ),
  );

  // Sync external URL navigation (e.g. from CommandPalette or browser back/forward)
  useEffect(() => {
    const nextQ = searchParams.get('q') ?? '';
    const nextFormat = searchParams.get('format') || '__all__';
    const nextRepo = searchParams.get('repo') || '__all__';
    const nextSha = searchParams.get('sha256') ?? '';
    const nextNs = searchParams.get('namespace') ?? '';
    const nextName = searchParams.get('name') ?? '';
    const nextVer = searchParams.get('version') ?? '';
    const nextProps = searchParams.getAll('property').filter((p) => Boolean(parsePropertyFilter(p)));
    const nextOffset = Math.max(0, Number(searchParams.get('offset') ?? '0') || 0);

    if (nextQ !== q) setQ(nextQ);
    if (nextFormat !== format) setFormat(nextFormat);
    if (nextRepo !== repo) setRepo(nextRepo);
    if (nextSha !== sha256) setSha256(nextSha);
    if (nextNs !== namespace) setNamespace(nextNs);
    if (nextName !== name) setName(nextName);
    if (nextVer !== version) setVersion(nextVer);
    if (nextProps.join('\0') !== properties.join('\0')) setProperties(nextProps);
    if (nextOffset !== offset) setOffset(nextOffset);
  }, [searchParams]);

  const debouncedQ = useDebouncedValue(q.trim(), 300);
  const debouncedSha = useDebouncedValue(sha256.trim(), 300);
  const debouncedNamespace = useDebouncedValue(namespace.trim(), 300);
  const debouncedName = useDebouncedValue(name.trim(), 300);
  const debouncedVersion = useDebouncedValue(version.trim(), 300);

  // Sync state -> URL Query
  useEffect(() => {
    const next = new URLSearchParams();
    if (debouncedQ) next.set('q', debouncedQ);
    if (format !== '__all__') next.set('format', format);
    if (repo !== '__all__') next.set('repo', repo);
    if (debouncedSha) next.set('sha256', debouncedSha);
    if (debouncedNamespace) next.set('namespace', debouncedNamespace);
    if (debouncedName) next.set('name', debouncedName);
    if (debouncedVersion) next.set('version', debouncedVersion);
    for (const p of properties) next.append('property', p);
    if (offset > 0) next.set('offset', String(offset));

    if (next.toString() !== searchParams.toString()) {
      setSearchParams(next, { replace: true });
    }
  }, [
    debouncedQ,
    format,
    repo,
    debouncedSha,
    debouncedNamespace,
    debouncedName,
    debouncedVersion,
    properties,
    offset,
    searchParams,
    setSearchParams,
  ]);

  const formatsQuery = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const reposQuery = useRepositoryDirectory();

  const searchQuery = useQuery({
    queryKey: [
      'search',
      {
        q: debouncedQ,
        format,
        repo,
        sha256: debouncedSha,
        namespace: debouncedNamespace,
        name: debouncedName,
        version: debouncedVersion,
        properties,
        offset,
      },
    ],
    queryFn: async () =>
      unwrap(
        await searchAssets({
          query: {
            q: debouncedQ || undefined,
            format: format === '__all__' ? undefined : format,
            repo: repo === '__all__' ? undefined : repo,
            sha256: debouncedSha || undefined,
            namespace: debouncedNamespace || undefined,
            name: debouncedName || undefined,
            version: debouncedVersion || undefined,
            property: properties.length > 0 ? properties : undefined,
            limit: PAGE_SIZE,
            offset,
          },
        }),
      ),
  });

  const items = searchQuery.data?.items ?? [];
  const total = searchQuery.data?.total ?? 0;
  const formatList = formatsQuery.data?.items ?? [];
  const visibleRepos = (reposQuery.data?.items ?? []).filter((r) => isAuthenticated || r.anonymousRead);

  const resetOffset = () => setOffset(0);
  const advCount =
    [repo !== '__all__' ? repo : '', namespace, name, version].filter((v) => v.trim() !== '').length +
    properties.length;
  const hasAnyFilter = Boolean(q.trim() || format !== '__all__' || sha256.trim() || advCount > 0);

  const addPropertyFilter = () => {
    const parsed = parsePropertyFilter(propDraft);
    if (!parsed) {
      setPropError(t('search.propertyInvalid'));
      return;
    }
    const formatted = formatPropertyFilter(parsed);
    if (!properties.includes(formatted)) {
      setProperties((prev) => [...prev, formatted]);
      resetOffset();
    }
    setPropDraft('');
    setPropError('');
  };

  const clearAll = () => {
    setQ('');
    setFormat('__all__');
    setSha256('');
    setRepo('__all__');
    setNamespace('');
    setName('');
    setVersion('');
    setProperties([]);
    setPropDraft('');
    setPropError('');
    setOffset(0);
  };

  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1
            className="text-[19px] font-semibold tracking-[-0.02em]"
            style={{ color: 'var(--text-primary)' }}
          >
            {t('search.title')}
          </h1>
          <p className="mt-0.5 text-xs" style={{ color: 'var(--text-muted)' }}>
            {t('search.subtitle')}
          </p>
        </div>

        <div className="flex items-center gap-2">
          {hasAnyFilter && (
            <Button size="sm" variant="ghost" onClick={clearAll}>
              <X className="h-3.5 w-3.5" />
              {t('common.clearFilters')}
            </Button>
          )}
          <Button size="sm" variant="secondary" onClick={() => setShowAdvanced((v) => !v)}>
            <Filter className="h-3.5 w-3.5" />
            {showAdvanced ? t('search.hideAdvanced') : t('search.showAdvanced')}
            {advCount > 0 && (
              <span
                className="rounded px-1 font-mono text-[10px]"
                style={{ backgroundColor: 'var(--accent-soft)', color: 'var(--accent-text)' }}
              >
                {advCount}
              </span>
            )}
          </Button>
        </div>
      </div>

      {/* Primary filter bar */}
      <div
        className="space-y-3 border-b px-6 py-3"
        style={{
          backgroundColor: 'var(--bg-subtle)',
          borderColor: 'var(--border-subtle)',
        }}
      >
        <div className="grid grid-cols-1 gap-2.5 md:grid-cols-12">
          <TextInput
            value={q}
            onChange={(val) => {
              setQ(val);
              resetOffset();
            }}
            clearable
            placeholder={t('search.queryPlaceholder')}
            leftIcon={<Search className="h-3.5 w-3.5" />}
            className="md:col-span-5"
          />
          <div className="md:col-span-3">
            <AppSelect
              searchable
              value={format}
              onValueChange={(val) => {
                setFormat(val);
                resetOffset();
              }}
              options={[
                { value: '__all__', label: t('common.allFormats') },
                ...formatList.map((f) => ({
                  value: f.name,
                  label: f.displayName,
                  icon: <FormatIcon format={f.name} size="sm" />,
                })),
              ]}
            />
          </div>
          <TextInput
            value={sha256}
            onChange={(val) => {
              setSha256(val);
              resetOffset();
            }}
            clearable
            placeholder={t('search.sha256Placeholder')}
            leftIcon={<Hash className="h-3.5 w-3.5" />}
            className="md:col-span-4"
          />
        </div>

        {showAdvanced && (
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-4">
            <AppSelect
              searchable
              label={t('search.fieldRepo')}
              value={repo}
              onValueChange={(val) => {
                setRepo(val);
                resetOffset();
              }}
              options={[
                { value: '__all__', label: t('search.allRepos') },
                ...visibleRepos.map((r) => ({
                  value: r.name,
                  label: r.name,
                  description: `${r.format} · ${r.type}`,
                  icon: <FormatIcon format={r.format} size="sm" />,
                })),
              ]}
            />
            <TextInput
              label={t('search.fieldNamespace')}
              value={namespace}
              onChange={(val) => {
                setNamespace(val);
                resetOffset();
              }}
              clearable
              placeholder="com.acme / @scope"
            />
            <TextInput
              label={t('search.fieldName')}
              value={name}
              onChange={(val) => {
                setName(val);
                resetOffset();
              }}
              clearable
              placeholder="demo-lib"
            />
            <TextInput
              label={t('search.fieldVersion')}
              value={version}
              onChange={(val) => {
                setVersion(val);
                resetOffset();
              }}
              clearable
              placeholder="1.0.0"
            />
            <div className="space-y-1.5 sm:col-span-2 lg:col-span-4">
              <div className="flex items-end gap-2">
                <div className="flex-1">
                  <TextInput
                    label={t('search.fieldProperty')}
                    value={propDraft}
                    onChange={(val) => {
                      setPropDraft(val);
                      if (propError) setPropError('');
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        addPropertyFilter();
                      }
                    }}
                    placeholder={t('search.propertyPlaceholder')}
                    leftIcon={<Tag className="h-3.5 w-3.5" />}
                  />
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant="secondary"
                  disabled={!propDraft.trim()}
                  onClick={addPropertyFilter}
                  className="h-8"
                >
                  <Plus className="h-3.5 w-3.5" />
                  {t('search.propertyAdd')}
                </Button>
              </div>
              {propError && (
                <p className="text-[11px]" style={{ color: 'var(--status-danger-text)' }}>
                  {propError}
                </p>
              )}
              {properties.length > 0 && (
                <div className="flex flex-wrap gap-1.5 pt-1">
                  {properties.map((p) => (
                    <span
                      key={p}
                      className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-[11px]"
                      style={{
                        borderColor: 'var(--border-subtle)',
                        backgroundColor: 'var(--bg-surface)',
                        color: 'var(--text-primary)',
                      }}
                    >
                      {p}
                      <button
                        type="button"
                        onClick={() => {
                          setProperties((prev) => prev.filter((item) => item !== p));
                          resetOffset();
                        }}
                        aria-label={`${t('common.delete')} ${p}`}
                        className="cursor-pointer rounded p-0.5 hover:bg-[var(--bg-hover)]"
                        style={{ color: 'var(--text-muted)' }}
                      >
                        <X className="h-3 w-3" />
                      </button>
                    </span>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Results count & pagination bar */}
      <div
        className="flex items-center justify-between border-b px-6 py-2 text-xs"
        style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
      >
        <span className="tabular-nums">
          {searchQuery.isFetching
            ? t('common.loading')
            : t('search.resultCount', { count: total })}
        </span>
        {total > PAGE_SIZE && (
          <div className="flex items-center gap-2">
            <Button
              size="sm"
              variant="secondary"
              disabled={offset === 0}
              onClick={() => setOffset((o) => Math.max(0, o - PAGE_SIZE))}
            >
              {t('search.prev')}
            </Button>
            <span className="tabular-nums">
              {offset + 1}–{Math.min(offset + PAGE_SIZE, total)} / {total}
            </span>
            <Button
              size="sm"
              variant="secondary"
              disabled={offset + PAGE_SIZE >= total}
              onClick={() => setOffset((o) => o + PAGE_SIZE)}
            >
              {t('search.next')}
            </Button>
          </div>
        )}
      </div>

      {searchQuery.isError ? (
        <ErrorState error={searchQuery.error} onRetry={() => void searchQuery.refetch()} />
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[780px] table-fixed text-left text-xs">
            <colgroup>
              <col className="w-[24%]" />
              <col className="w-[18%]" />
              <col className="w-[16%]" />
              <col className="w-[8%]" />
              <col className="w-[12%]" />
              <col className="w-[15%]" />
              <col className="w-[7%]" />
            </colgroup>
            <thead
              className="border-b text-[11px] font-medium uppercase tracking-wider"
              style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
            >
              <tr>
                <th className="whitespace-nowrap px-6 py-2.5">{t('search.colAsset')}</th>
                <th className="whitespace-nowrap px-3 py-2.5">{t('search.colRepo')}</th>
                <th className="whitespace-nowrap px-3 py-2.5">{t('search.colCoord')}</th>
                <th className="whitespace-nowrap px-3 py-2.5 text-right">{t('repos.colSize')}</th>
                <th className="whitespace-nowrap px-3 py-2.5">SHA-256</th>
                <th className="whitespace-nowrap px-3 py-2.5">{t('jobs.colUpdated')}</th>
                <th className="whitespace-nowrap px-5 py-2.5 text-right">{t('repos.colActions')}</th>
              </tr>
            </thead>
            <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
              {searchQuery.isLoading ? (
                <TableSkeleton rows={6} columns={7} />
              ) : items.length === 0 ? (
                <tr>
                  <td colSpan={7}>
                    <EmptyState
                      icon={<Search className="h-4 w-4" />}
                      title={t('search.empty')}
                      action={
                        hasAnyFilter ? (
                          <Button size="sm" variant="secondary" onClick={clearAll}>
                            {t('common.clearFilters')}
                          </Button>
                        ) : undefined
                      }
                    />
                  </td>
                </tr>
              ) : (
                items.map((item) => {
                  const repoHref = isAuthenticated
                    ? `/repositories/${item.repoId}`
                    : `/public/repositories/${item.repoId}`;
                  const fullDownloadUrl = `${window.location.origin}${item.downloadPath}`;
                  const coordFull = item.name
                    ? `${item.namespace ? `${item.namespace}/` : ''}${item.name}${item.version ? `@${item.version}` : ''}`
                    : '';
                  return (
                    <tr key={item.assetId} className="lin-row" style={{ borderColor: 'var(--border-subtle)' }}>
                      <td className="px-6 py-2.5">
                        <Link
                          to={`${repoHref}?path=${encodeURIComponent(item.path)}`}
                          className="block truncate font-mono font-medium hover:underline"
                          style={{ color: 'var(--text-primary)' }}
                          title={item.path}
                        >
                          {item.path}
                        </Link>
                      </td>
                      <td className="px-3 py-2.5">
                        <div className="flex min-w-0 items-center gap-2">
                          <FormatIcon format={item.format} size="sm" framed />
                          <Link
                            to={repoHref}
                            className="truncate font-medium hover:underline"
                            style={{ color: 'var(--text-primary)' }}
                            title={`${item.repoName} (${item.format} · ${item.repoType})`}
                          >
                            {item.repoName}
                          </Link>
                        </div>
                      </td>
                      <td className="px-3 py-2.5 font-mono">
                        {item.name ? (
                          <div className="truncate" title={coordFull}>
                            {item.namespace && (
                              <span style={{ color: 'var(--text-muted)' }}>{item.namespace}/</span>
                            )}
                            <span style={{ color: 'var(--text-primary)' }}>{item.name}</span>
                            {item.version && (
                              <span style={{ color: 'var(--accent-text)' }}>@{item.version}</span>
                            )}
                          </div>
                        ) : (
                          <span style={{ color: 'var(--text-muted)' }}>—</span>
                        )}
                      </td>
                      <td className="tabular-nums whitespace-nowrap px-3 py-2.5 text-right" style={{ color: 'var(--text-secondary)' }}>
                        {formatBytes(item.sizeBytes)}
                      </td>
                      <td className="px-3 py-2.5 font-mono" style={{ color: 'var(--text-muted)' }}>
                        <span className="inline-flex items-center gap-1" title={item.sha256}>
                          <span>{item.sha256.slice(0, 10)}…</span>
                          <CopyButton value={item.sha256} />
                        </span>
                      </td>
                      <td className="tabular-nums truncate px-3 py-2.5" style={{ color: 'var(--text-muted)' }} title={formatDate(item.updatedAt)}>
                        {formatDate(item.updatedAt)}
                      </td>
                      <td className="whitespace-nowrap px-5 py-2.5 text-right">
                        <div className="inline-flex items-center gap-0.5">
                          <CopyButton value={fullDownloadUrl} title={t('search.copyUrl')} />
                          <a
                            href={item.downloadPath}
                            className="rounded p-1 hover:bg-[var(--bg-hover)]"
                            style={{ color: 'var(--text-secondary)' }}
                            title={t('common.download')}
                            aria-label={t('common.download')}
                          >
                            <Download className="h-3.5 w-3.5" />
                          </a>
                        </div>
                      </td>
                    </tr>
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
