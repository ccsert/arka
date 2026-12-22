import { useEffect, useRef } from 'react';
import { useInfiniteQuery } from '@tanstack/react-query';
import { FileCode2 } from 'lucide-react';
import { listRepositoryAssets } from '../client/sdk.gen';
import type { Artifact, Asset } from '../client/types.gen';
import { formatBytes, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';

const FILE_PAGE_SIZE = 200;

export function VersionFiles({ repoId, version, locatedAsset, selectedPath, onSelect }: {
  repoId: string;
  version: Artifact;
  locatedAsset?: Asset;
  selectedPath: string;
  onSelect: (path: string) => void;
}) {
  const { t } = useI18n();
  const selectedButton = useRef<HTMLButtonElement>(null);
  const query = useInfiniteQuery({
    queryKey: ['repository', repoId, 'artifact-assets', version.id],
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => unwrap(await listRepositoryAssets({
      path: { id: repoId }, query: { artifactId: version.id, limit: FILE_PAGE_SIZE, offset: pageParam }, signal,
    })),
    getNextPageParam: (page, _, offset) => {
      const count = page.items?.length ?? 0;
      return count > 0 && offset + count < page.total ? offset + count : undefined;
    },
  });
  const loaded = query.data?.pages.flatMap((page) => page.items ?? []) ?? [];
  const files = locatedAsset && !loaded.some((file) => file.path === locatedAsset.path) ? [locatedAsset, ...loaded] : loaded;
  const first = loaded.find((file) => !/\.(sha1|sha256|sha512|md5|asc|sig)$/i.test(file.path)) ?? loaded[0];
  useEffect(() => {
    if (!selectedPath && first) onSelect(first.path);
  }, [first, selectedPath, onSelect]);
  useEffect(() => {
    selectedButton.current?.scrollIntoView?.({ block: 'nearest' });
  }, [selectedPath, locatedAsset?.path]);

  const total = query.data?.pages[0]?.total;
  // With one file its name and details already appear in the inspector.
  if (total === 1 && (selectedPath === first?.path || selectedPath === locatedAsset?.path)) return null;
  if (!query.data && locatedAsset && !query.isError) return null;
  return (
    <section aria-label={t('browser.versionFiles')} className="border-b border-[var(--border-subtle)] px-5 py-3">
      <header className="mb-2 flex items-center justify-between gap-3 text-xs">
        <h3 className="min-w-0 truncate font-semibold">{t('browser.versionFiles')} <span className="font-mono text-[var(--text-muted)]">{version.version}</span></h3>
        {total !== undefined && <span role="status" className="shrink-0 tabular-nums text-[var(--text-muted)]">
          {t('browser.artifactFileCount', { loaded: files.length, total })}
        </span>}
      </header>
      {query.isLoading && <p role="status" className="text-xs text-[var(--text-muted)]">{t('common.loading')}</p>}
      {!query.isLoading && !query.isError && files.length === 0 && <p className="text-xs">{t('browser.artifactNoAssets')}</p>}
      <div className="max-h-44 overflow-y-auto">
        {files.map((file) => {
          const active = selectedPath === file.path;
          return <button key={file.id} type="button" ref={active ? selectedButton : undefined} aria-current={active ? 'true' : undefined}
            onClick={() => onSelect(file.path)} title={file.path}
            className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs hover:bg-[var(--bg-hover)]"
            style={{ backgroundColor: active ? 'var(--bg-active)' : undefined }}>
            <FileCode2 className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
            <span className="min-w-0 flex-1 truncate font-mono">{file.path.split('/').pop()}</span>
            <span className="shrink-0 tabular-nums text-[var(--text-muted)]">{formatBytes(file.sizeBytes)}</span>
          </button>;
        })}
      </div>
      {query.isError && <p role="alert" className="my-1 break-words text-xs text-[var(--status-danger-text)]">{query.error.message}</p>}
      {(query.hasNextPage || query.isError) && <Button size="sm" variant="secondary" disabled={query.isFetching}
        onClick={() => void (query.hasNextPage ? query.fetchNextPage() : query.refetch())}>
        {t(query.isFetching ? 'common.loading' : query.isError ? 'common.retry' : 'browser.loadMore')}
      </Button>}
    </section>
  );
}
