import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { Download, Filter, Hash, Search, X } from 'lucide-react';
import { listFormats, searchAssets } from '../client/sdk.gen';
import { Button } from '../components/ui/Button';
import { CopyButton } from '../components/ui/CopyButton';
import { FormatIcon, RepoTypeBadge } from '../components/ui/FormatIcon';
import { TextInput } from '../components/ui/Input';
import { AppSelect } from '../components/ui/Select';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useAuth } from '../lib/auth';
import { useI18n } from '../lib/i18n';

const PAGE_SIZE = 50;

export function SearchPage() {
  const { t } = useI18n();
  const { principal } = useAuth();
  const isAuthenticated = Boolean(principal?.authenticated);

  const [q, setQ] = useState('');
  const [format, setFormat] = useState('__all__');
  const [repo, setRepo] = useState('');
  const [sha256, setSha256] = useState('');
  const [namespace, setNamespace] = useState('');
  const [name, setName] = useState('');
  const [version, setVersion] = useState('');
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [offset, setOffset] = useState(0);

  const formatsQuery = useQuery({
    queryKey: ['formats'],
    queryFn: async () => unwrap(await listFormats()),
  });

  const searchQuery = useQuery({
    queryKey: ['search', { q, format, repo, sha256, namespace, name, version, offset }],
    queryFn: async () =>
      unwrap(
        await searchAssets({
          query: {
            q: q.trim() || undefined,
            format: format === '__all__' ? undefined : format,
            repo: repo.trim() || undefined,
            sha256: sha256.trim() || undefined,
            namespace: namespace.trim() || undefined,
            name: name.trim() || undefined,
            version: version.trim() || undefined,
            limit: PAGE_SIZE,
            offset,
          },
        }),
      ),
  });

  const items = searchQuery.data?.items ?? [];
  const total = searchQuery.data?.total ?? 0;
  const formatList = formatsQuery.data?.items ?? [];

  const resetOffset = () => setOffset(0);
  const advCount = [repo, namespace, name, version].filter((v) => v.trim() !== '').length;
  const hasAnyFilter = Boolean(q.trim() || format !== '__all__' || sha256.trim() || advCount > 0);

  const clearAll = () => {
    setQ('');
    setFormat('__all__');
    setSha256('');
    setRepo('');
    setNamespace('');
    setName('');
    setVersion('');
    setOffset(0);
  };

  return (
    <div>
      <div
        className="flex flex-wrap items-center justify-between gap-3 border-b px-6 py-4"
        style={{ borderColor: 'var(--border-subtle)' }}
      >
        <div>
          <h1 className="text-[15px] font-semibold tracking-tight" style={{ color: 'var(--text-primary)' }}>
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
            <TextInput
              label={t('search.fieldRepo')}
              value={repo}
              onChange={(val) => {
                setRepo(val);
                resetOffset();
              }}
              clearable
              placeholder="maven-releases"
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

      {searchQuery.isError && (
        <div className="border-b px-6 py-3 text-xs text-rose-600 dark:text-rose-400" style={{ borderColor: 'var(--border-subtle)' }}>
          {searchQuery.error.message}
        </div>
      )}

      {/* Constrained full-bleed results table — zero horizontal overflow at 1440px */}
      <div className="overflow-x-auto">
        <table className="w-full table-fixed text-left text-xs">
          <colgroup>
            <col className="w-[26%]" />
            <col className="w-[17%]" />
            <col className="w-[16%]" />
            <col className="w-[7%]" />
            <col className="w-[12%]" />
            <col className="w-[15%]" />
            <col className="w-[7%]" />
          </colgroup>
          <thead
            className="border-b text-[11px] font-medium uppercase tracking-wider"
            style={{ borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
          >
            <tr>
              <th className="px-6 py-2.5">{t('search.colAsset')}</th>
              <th className="px-3 py-2.5">{t('search.colRepo')}</th>
              <th className="px-3 py-2.5">{t('search.colCoord')}</th>
              <th className="px-3 py-2.5 text-right">{t('repos.colSize')}</th>
              <th className="px-3 py-2.5">SHA-256</th>
              <th className="px-3 py-2.5">{t('jobs.colUpdated')}</th>
              <th className="px-5 py-2.5 text-right">{t('repos.colActions')}</th>
            </tr>
          </thead>
          <tbody className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
            {items.length === 0 ? (
              <tr>
                <td colSpan={7} className="px-6 py-12 text-center" style={{ color: 'var(--text-muted)' }}>
                  {searchQuery.isLoading ? t('common.loading') : t('search.empty')}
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
                      <div className="flex min-w-0 items-center gap-1.5">
                        <FormatIcon format={item.format} size="sm" />
                        <Link
                          to={repoHref}
                          className="truncate font-medium hover:underline"
                          style={{ color: 'var(--text-primary)' }}
                          title={item.repoName}
                        >
                          {item.repoName}
                        </Link>
                        <span className="hidden shrink-0 xl:inline-flex">
                          <RepoTypeBadge type={item.repoType} />
                        </span>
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
    </div>
  );
}
