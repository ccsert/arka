import { useEffect, useId, useState, type ReactNode } from 'react';
import { useInfiniteQuery } from '@tanstack/react-query';
import { ChevronDown, ChevronRight, Package } from 'lucide-react';
import { listRepositoryArtifacts } from '../client/sdk.gen';
import type { Artifact } from '../client/types.gen';
import { formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { Button } from './ui/Button';

const VERSION_PAGE = 50;

export function ArtifactComponentGroup({
  component, locatedVersion, renderVersion,
}: {
  component: Artifact;
  locatedVersion?: Artifact;
  renderVersion: (version: Artifact) => ReactNode;
}) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState(Boolean(locatedVersion));
  const id = useId();
  const { repoId, namespace, name, updatedAt } = component;
  const locatedID = locatedVersion?.id;
  useEffect(() => {
    if (locatedID) setExpanded(true);
  }, [locatedID]);

  const query = useInfiniteQuery({
    queryKey: ['repository', repoId, 'component-versions', namespace, name],
    enabled: expanded,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => unwrap(await listRepositoryArtifacts({
      path: { id: repoId },
      query: { componentNamespace: namespace || undefined, componentName: name, limit: VERSION_PAGE, offset: pageParam },
      signal,
    })),
    getNextPageParam: (page, _, offset) => {
      const count = page.items?.length ?? 0;
      return count > 0 && offset + count < page.total ? offset + count : undefined;
    },
  });
  const loaded = query.data?.pages.flatMap((page) => page.items ?? []) ?? [];
  const versions = locatedVersion && !loaded.some((v) => v.id === locatedVersion.id)
    ? [locatedVersion, ...loaded] : loaded;
  const Chevron = expanded ? ChevronDown : ChevronRight;
  return (
    <div>
      <button type="button" aria-expanded={expanded} aria-controls={id}
        aria-current={locatedVersion ? 'true' : undefined} onClick={() => setExpanded((v) => !v)}
        className="flex w-full items-center gap-2 px-4 py-3 text-left text-xs hover:bg-[var(--bg-hover)]"
        style={{ backgroundColor: locatedVersion ? 'var(--bg-active)' : undefined }}>
        <Chevron size={14} className="shrink-0" />
        <Package size={15} className="shrink-0 text-[var(--accent)]" />
        <span className="min-w-0 flex-1 truncate font-mono font-medium" title={namespace ? namespace + '/' + name : name}>
          {namespace ? namespace + '/' : ''}{name}
        </span>
        <span className="shrink-0 text-[10px] tabular-nums text-[var(--text-muted)]">{formatDate(updatedAt)}</span>
      </button>
      <div id={id} hidden={!expanded} className="border-l border-[var(--border-subtle)] pl-3">
        {expanded && (
          <>
            {versions.map(renderVersion)}
            {query.isLoading && <p className="p-2 text-xs" role="status">{t('common.loading')}</p>}
            {query.isError && <Button size="sm" variant="secondary" onClick={() => void (query.isFetchNextPageError ? query.fetchNextPage() : query.refetch())}>{t('common.retry')}</Button>}
            {query.hasNextPage && !query.isFetchNextPageError && <Button size="sm" variant="secondary" disabled={query.isFetchingNextPage}
              onClick={() => void query.fetchNextPage()}>{t('browser.loadMore')}</Button>}
          </>
        )}
      </div>
    </div>
  );
}
