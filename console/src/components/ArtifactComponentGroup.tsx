import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { useInfiniteQuery } from '@tanstack/react-query';
import { ChevronDown, ChevronRight, Package } from 'lucide-react';
import { listRepositoryArtifacts } from '../client/sdk.gen';
import type { Artifact } from '../client/types.gen';
import { unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { NavigationRow } from './ui/NavigationRow';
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
  const { repoId, namespace, name } = component;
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
  const children = useRef<HTMLDivElement>(null);
  // The located version may move after the first page arrives.
  useEffect(() => {
    if (expanded && locatedID) {
      children.current?.querySelector('[aria-current="true"]')?.scrollIntoView?.({ block: 'nearest' });
    }
  }, [expanded, locatedID, query.isSuccess]);
  const Chevron = expanded ? ChevronDown : ChevronRight;
  const label = namespace ? namespace + '/' + name : name;
  const collapsedCurrent = !expanded ? locatedVersion : undefined;
  return (
    <div>
      <div className="sticky top-0 z-10 bg-[var(--bg-surface)]">
        <NavigationRow aria-expanded={expanded} aria-controls={id} aria-label={label}
          aria-current={collapsedCurrent ? 'true' : undefined} onClick={() => setExpanded((v) => !v)}
          className="h-9 items-center gap-2 px-2">
          <Chevron size={14} className="shrink-0 text-[var(--text-muted)]" />
          <Package size={15} className={expanded ? 'shrink-0 text-[var(--accent-text)]' : 'shrink-0'} />
          <span className="min-w-0 flex-1 truncate text-[13px] font-medium" title={label}>{label}</span>
          {collapsedCurrent && <span className="max-w-[40%] truncate font-mono" title={collapsedCurrent.version}>
            {collapsedCurrent.version || '—'}
          </span>}
        </NavigationRow>
      </div>
      <div id={id} ref={children} hidden={!expanded} className="mb-1 ml-[37px] border-l border-[var(--border-subtle)] pl-2">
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
