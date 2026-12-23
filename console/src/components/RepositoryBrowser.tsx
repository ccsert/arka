import { fileOnly, repositoryAssetPage } from '../lib/repositoryQueries';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  FileCode2,
  Folder,
  FolderOpen,
  FolderTree,
  Layers,
  List,
  Loader2,
  Lock,
  MoreHorizontal,
  Package,
  Search,
  ShieldAlert,
  ShieldCheck,
  Terminal,
  Trash2,
  Upload,
  User as UserIcon,
} from 'lucide-react';
import {
  browseRepositoryTree,
  getRepositoryAssetDetail,
  getAssetSbom,
  listRepositoryArtifacts,
  listRepositoryAssets,
} from '../client/sdk.gen';
import type {
  Artifact,
  Asset,
  AssetDetailResponse,
  AssetEvidenceStatus,
  AssetEvidenceStatusList,
  AssetTreeDirectory,
  AssetTreeResponse,
  DirectoryDeleteResponse,
  Repository,
} from '../client/types.gen';
import { AssetRetentionDecision } from './RetentionDecision';
import { AssetDownloadLink } from './AssetDownloadLink';
import { OciImagesBrowser } from './OciImagesBrowser';
import { parseOciTagPath } from '../lib/ociBrowser';
import { AssetRoleLabel, duplicateFilenames, VersionFiles } from './VersionFiles';
import { ArtifactComponentGroup } from './ArtifactComponentGroup';
import { AssetPropertiesSection } from './AssetPropertiesSection';
import { AssetSbomSection } from './AssetSbomSection';
import { LicenseOutcomeBadge, LicenseTerms } from './licenses/LicenseControls';
import { buildAssetSbomQueryKey } from '../lib/m4Payloads';
import { DirectoryDeleteModal } from './DirectoryDeleteModal';
import { MultiFileUploadModal } from './MultiFileUploadModal';
import { Button } from './ui/Button';
import { ErrorState } from './ui/ErrorState';
import { CopyButton } from './ui/CopyButton';
import { FormatIcon } from './ui/FormatIcon';
import { TextInput } from './ui/Input';
import { AppSelect } from './ui/Select';
import { copyToClipboard } from '../lib/clipboard';
import { formatBytes, formatDate, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { isPathWithinDirectoryPrefix } from '../lib/m3Payloads';
import { useToast } from './ui/Toast';

type ViewMode = 'images' | 'tree' | 'packages' | 'list';

const TREE_PAGE_SIZE = 100;
const LIST_PAGE_SIZE = 50;

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function formatAttrLabel(key: string): string {
  return key.replace(/[_-]+/g, ' ');
}

export function RepositoryBrowser({
  repo,
  totalAssetCount,
  canWrite,
  canDirectoryDelete = false,
  canExplainRetention = false,
  initialUploadOpen = false,
  showAssetEvidence,
  onDeleteAsset,
  deletingAsset,
}: {
  repo: Repository;
  totalAssetCount: number | undefined;
  canWrite: boolean;
  canDirectoryDelete?: boolean;
  canExplainRetention?: boolean;
  initialUploadOpen?: boolean;
  showAssetEvidence: boolean;
  onDeleteAsset: (path: string) => void;
  deletingAsset: boolean;
}) {
  const { t } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();
  const initialPath = searchParams.get('path') ?? '';
  const isOCI = repo.format === 'oci';
  const hasPackages = !isOCI && !fileOnly(repo.format);
  const initialView = searchParams.get('view');
  const [viewMode, setViewMode] = useState<ViewMode>(() => {
    if (initialUploadOpen) return 'tree';
    if (initialView === 'packages' && hasPackages) return 'packages';
    if (initialView === 'list' || initialView === 'tree') return initialView;
    return isOCI && (!initialPath || parseOciTagPath(initialPath)) ? 'images' : 'tree';
  });
  const [showRawOCI, setShowRawOCI] = useState(() => Boolean(isOCI && initialPath && !parseOciTagPath(initialPath)));
  const [filter, setFilter] = useState('');
  const [uploadModalOpen, setUploadModalOpen] = useState(initialUploadOpen);
  const [listOffset, setListOffset] = useState(0);
  const [pkgOffset, setPkgOffset] = useState(0);
  const [treeGeneration, setTreeGeneration] = useState(0);
  const [pendingDeleteDir, setPendingDeleteDir] = useState<AssetTreeDirectory | null>(null);
  const didAutoSelectRef = useRef(false);

  useEffect(() => {
    didAutoSelectRef.current = false;
  }, [repo.id]);

  useEffect(() => {
    if (initialUploadOpen && canWrite && repo.type === 'hosted' && repo.writePolicy !== 'deny') {
      setUploadModalOpen(true);
    }
  }, [initialUploadOpen, canWrite, repo.type, repo.writePolicy]);

  const queryPath = searchParams.get('path') ?? '';
  const [selectedPath, setSelectedPath] = useState(queryPath);
  const [openedVersion, setOpenedVersion] = useState<Artifact>();

  useEffect(() => {
    if (queryPath !== selectedPath) {
      if (!queryPath) didAutoSelectRef.current = true;
      setOpenedVersion(undefined);
      setSelectedPath(queryPath);
    }
  }, [queryPath]);
  useEffect(() => {
    if (initialView === 'packages' && hasPackages) setViewMode('packages');
    if (initialView === 'list' || initialView === 'tree') setViewMode(initialView);
  }, [initialView, hasPackages]);


  const selectAssetPath = (path: string) => {
    setSelectedPath(path);
    const next = new URLSearchParams(searchParams);
    next.set('path', path);
    next.delete('licenseRepo');
    setSearchParams(next, { replace: true });
  };

  const clearSelectedPath = () => {
    setSelectedPath('');
    if (searchParams.has('path')) {
      const next = new URLSearchParams(searchParams);
      next.delete('path');
      next.delete('licenseRepo');
      setSearchParams(next, { replace: true });
    }
  };

  const handleDirectoryDeleted = (res: DirectoryDeleteResponse) => {
    setTreeGeneration((prev) => prev + 1);
    setListOffset(0);
    setPkgOffset(0);
    if (selectedPath && isPathWithinDirectoryPrefix(selectedPath, res.prefix)) {
      didAutoSelectRef.current = true;
      clearSelectedPath();
    }
  };

  // Server-side paginated assets query (used in List mode AND when prefix filter is typed in Tree mode).
  const isFiltered = filter.trim().length > 0;
  const showFilteredEvidence = showAssetEvidence && viewMode === 'tree' && isFiltered;
  const treeRoot = isOCI && !showRawOCI ? 'manifests/tags/' : '';
  const assetPrefix = treeRoot && !filter.trim().startsWith(treeRoot) ? treeRoot + filter.trim() : filter.trim();
  const { queryKey: assetPageKey, staleTime } = repositoryAssetPage(repo.id, assetPrefix, listOffset);
  const pagedAssetsQuery = useQuery({
    queryKey: showFilteredEvidence ? ['repository', repo.id, 'assets-paged-evidence', assetPrefix, listOffset] : assetPageKey,
    staleTime,
    queryFn: async ({ signal }) =>
      unwrap(await listRepositoryAssets({
        path: { id: repo.id },
        query: {
          prefix: assetPrefix || undefined,
          order: 'version',
          limit: LIST_PAGE_SIZE,
          offset: listOffset,
          includeEvidence: showFilteredEvidence || undefined,
        },
        signal,
      })),
    enabled: Boolean(repo.id) && viewMode !== 'images' && (viewMode === 'list' || isFiltered || !selectedPath),
  });

  // Server-side paginated logical artifacts query (used in Packages mode).
  const pagedArtifactsQuery = useQuery({
    queryKey: ['repository', repo.id, 'artifact-components', filter.trim(), pkgOffset],
    enabled: Boolean(repo.id) && viewMode === 'packages',
    queryFn: async () =>
      unwrap(
        await listRepositoryArtifacts({
          path: { id: repo.id },
          query: {
            q: filter.trim() || undefined,
            groupBy: 'component',
            limit: LIST_PAGE_SIZE,
            offset: pkgOffset,
          },
        }),
      ),
  });

  // Auto-select first primary asset once on initial open when no ?path= is provided.
  useEffect(() => {
    if (viewMode === 'images' || viewMode === 'packages' || selectedPath || didAutoSelectRef.current) return;
    const firstBatch = pagedAssetsQuery.data?.items ?? [];
    if (firstBatch.length === 0) return;
    const primary = firstBatch[0];
    if (primary) {
      didAutoSelectRef.current = true;
      setSelectedPath(primary.path);
    }
  }, [selectedPath, pagedAssetsQuery.data, viewMode]);

  const detailQuery = useQuery({
    queryKey: ['repository', repo.id, 'asset-detail', selectedPath],
    enabled: Boolean(repo.id) && Boolean(selectedPath),
    queryFn: async () =>
      unwrap(await getRepositoryAssetDetail({ path: { id: repo.id }, query: { path: selectedPath } })),
  });

  const locatedDetail = detailQuery.data?.asset.path === selectedPath ? detailQuery.data : undefined;
  const loadedAssets = pagedAssetsQuery.data?.items ?? [];
  const pagedAssets = viewMode === 'list' && !isFiltered && locatedDetail && !loadedAssets.some((a) => a.path === selectedPath)
    ? [locatedDetail.asset, ...loadedAssets] : loadedAssets;
  const selectedListButton = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (viewMode === 'list') selectedListButton.current?.scrollIntoView?.({ block: 'nearest' });
  }, [selectedPath, viewMode, pagedAssets.length]);
  const filteredEvidence = useAssetEvidenceByKey(pagedAssetsQuery.data?.evidence);
  const pagedAssetsTotal = pagedAssetsQuery.data?.total ?? 0;
  const pagedArtifacts = pagedArtifactsQuery.data?.items ?? [];
  const locatedArtifact = locatedDetail?.artifact;
  const activeVersion = locatedArtifact ?? openedVersion;
  const openVersion = (version: Artifact) => {
    if (activeVersion?.id === version.id) return;
    didAutoSelectRef.current = true;
    clearSelectedPath();
    setOpenedVersion(version);
  };
  const sameComponent = (a: Artifact) => Boolean(activeVersion && a.namespace === activeVersion.namespace && a.name === activeVersion.name);
  const components = !isFiltered && activeVersion && !pagedArtifacts.some(sameComponent) ? [activeVersion, ...pagedArtifacts] : pagedArtifacts;
  const pagedArtifactsTotal = pagedArtifactsQuery.data?.total ?? 0;
  const isReadOnlyHosted = repo.type === 'hosted' && repo.writePolicy === 'deny';

  const pullSnippet = detailQuery.data?.usageSnippets?.find((snippet) => snippet.title === 'docker pull');
  const inspector = !selectedPath ? (
              <div className="flex h-full min-h-64 items-center justify-center px-6 py-12 text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('browser.selectHint')}
              </div>
            ) : detailQuery.isLoading ? (
              <div className="px-6 py-12 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                {t('common.loading')}
              </div>
            ) : detailQuery.isError ? (
              <div className="px-6 py-8 text-xs" style={{ color: 'var(--status-danger-text)' }}>
                {detailQuery.error.message}
              </div>
            ) : detailQuery.data ? (
              <AssetInspectorPane
                canExplainRetention={canExplainRetention}
                repo={repo}
                detail={detailQuery.data}
                assessmentRepositoryId={searchParams.get('licenseRepo') || undefined}
                canDelete={canWrite && repo.type === 'hosted' && !isReadOnlyHosted}
                deleting={deletingAsset}
                onDelete={() => onDeleteAsset(detailQuery.data.asset.path)}
                onSelectSibling={selectAssetPath}
                hideSiblings={viewMode === 'packages' && Boolean(activeVersion)}
                hideUsage={viewMode === 'images' && Boolean(pullSnippet)}
              />
            ) : null;

  return (
    <div className="flex h-full min-h-0 flex-col">
      {/* Browser Toolbar */}
      <div
        className="flex shrink-0 flex-wrap items-center justify-between gap-2.5 border-b px-6 py-2"
        style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
      >
        <div
          className="inline-flex rounded-md border p-0.5"
          style={{ backgroundColor: 'var(--bg-surface)', borderColor: 'var(--border-subtle)' }}
        >
          {(
            [
              ...(isOCI ? [{ id: 'images', label: t('oci.images'), icon: Layers }] as const : []),
              { id: 'tree', label: t('browser.viewTree'), icon: FolderTree },
              ...(hasPackages ? [{ id: 'packages', label: t(repo.format === 'huggingface' ? 'browser.revisions' : 'browser.viewPackages'), icon: Package }] as const : []),
              { id: 'list', label: t('browser.viewList'), icon: List },
            ] as const
          ).map((opt) => {
            const Icon = opt.icon;
            const active = viewMode === opt.id;
            return (
              <button
                key={opt.id}
                type="button"
                aria-pressed={active}
                onClick={() => {
                  setViewMode(opt.id);
                  setFilter('');
                  if (opt.id !== 'packages') setOpenedVersion(undefined);
                  const next = new URLSearchParams(searchParams);
                  if (opt.id === 'images') next.delete('view'); else next.set('view', opt.id);
                  setSearchParams(next, { replace: true });
                  setListOffset(0);
                  setPkgOffset(0);
                }}
                className="inline-flex h-6 cursor-pointer items-center gap-1.5 rounded px-2 text-xs font-medium transition-colors"
                style={{
                  backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                  color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                }}
              >
                <Icon className="h-3 w-3" />
                <span>{opt.label}</span>
              </button>
            );
          })}
        </div>

        <div className="flex items-center gap-2">
          {isOCI && viewMode !== 'images' && (
            <Button type="button" size="sm" variant="secondary" aria-pressed={showRawOCI} onClick={() => {
              if (showRawOCI && !parseOciTagPath(selectedPath)) clearSelectedPath();
              setShowRawOCI(!showRawOCI);
              setListOffset(0);
              didAutoSelectRef.current = false;
            }}>{t('oci.internals')}</Button>
          )}
          {viewMode !== 'images' && <TextInput
            value={filter}
            onChange={(val) => {
              setFilter(val);
              setListOffset(0);
              setPkgOffset(0);
            }}
            clearable
            placeholder={
              viewMode === 'packages'
                ? t('browser.filterPkgPlaceholder')
                : t('browser.filterPrefixPlaceholder')
            }
            leftIcon={<Search className="h-3.5 w-3.5" />}
            className="w-56 sm:w-64"
          />}
          {canWrite && repo.type === 'hosted' && isOCI && !isReadOnlyHosted && (
            <Button size="sm" variant="secondary" onClick={() => setSearchParams({ tab: 'snippets' })}>
              {t('oci.pushGuide')}
            </Button>
          )}
          {canWrite && repo.type === 'hosted' && !isOCI && (
            <span
              className="inline-flex"
              title={isReadOnlyHosted ? t('repoDetail.uploadReadOnlyTip') : undefined}
            >
              <Button
                size="sm"
                variant="primary"
                disabled={isReadOnlyHosted}
                aria-disabled={isReadOnlyHosted}
                onClick={() => {
                  if (!isReadOnlyHosted) setUploadModalOpen(true);
                }}
              >
                {isReadOnlyHosted ? (
                  <Lock className="h-3.5 w-3.5" />
                ) : (
                  <Upload className="h-3.5 w-3.5" />
                )}
                {t('repoDetail.uploadBtn')}
              </Button>
            </span>
          )}
        </div>
      </div>

      {canWrite && isReadOnlyHosted && (
        <div
          role="status"
          className="flex shrink-0 items-center gap-2 border-b px-6 py-2 text-xs"
          style={{
            backgroundColor: 'var(--status-warning-bg)',
            borderColor: 'var(--status-warning-border)',
            color: 'var(--status-warning-text)',
          }}
        >
          <Lock className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          <span>{t('repoDetail.uploadReadOnlyTip')}</span>
        </div>
      )}

      {canWrite && repo.type === 'hosted' && !isOCI && !isReadOnlyHosted && (
        <MultiFileUploadModal
          open={uploadModalOpen}
          onOpenChange={setUploadModalOpen}
          repoId={repo.id}
          repoName={repo.name}
        />
      )}

      {canDirectoryDelete && (
        <DirectoryDeleteModal
          open={Boolean(pendingDeleteDir)}
          onOpenChange={(open) => {
            if (!open) setPendingDeleteDir(null);
          }}
          repoId={repo.id}
          repoName={repo.name}
          prefix={pendingDeleteDir?.prefix ?? null}
          onDeleted={handleDirectoryDeleted}
        />
      )}

      {viewMode === 'images' ? (
        <div className="min-h-0 flex-1">
          <OciImagesBrowser
            key={repo.id}
            name={repo.name}
            repoId={repo.id}
            selectedPath={selectedPath}
            onChooseTag={(path) => path ? selectAssetPath(path) : clearSelectedPath()}
            inspectRepository={canExplainRetention ? repo.id : undefined}
            canDeleteTags={canWrite && repo.type === 'hosted' && !isReadOnlyHosted}
            pullCommand={pullSnippet?.content}
            inspector={inspector}
          />
        </div>
      ) : totalAssetCount === 0 ? (
        <div className="px-6 py-16 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('repoDetail.noAssets')}
        </div>
      ) : (
        <div className="grid min-h-0 flex-1 grid-cols-1 grid-rows-[minmax(9rem,36%)_minmax(0,1fr)] overflow-hidden lg:grid-cols-12 lg:grid-rows-1">
          {/* Left Lazy-Loading / Paginated Navigator Pane */}
          <div
            className="flex min-h-0 flex-col border-b lg:col-span-5 lg:border-r lg:border-b-0"
            style={{ borderColor: 'var(--border-subtle)' }}
          >
            <div className="min-h-0 flex-1 overflow-y-auto">
              {viewMode === 'tree' && !isFiltered ? (
                <div className="p-2">
                  <LazyTreeLevel
                    repoId={repo.id}
                    prefix={treeRoot}
                    depth={0}
                    treeGeneration={treeGeneration}
                    canDirectoryDelete={canDirectoryDelete && !isReadOnlyHosted}
                    onRequestDeleteDir={setPendingDeleteDir}
                    selectedPath={selectedPath}
                    onSelectPath={selectAssetPath}
                    showAssetEvidence={showAssetEvidence}
                  />
                </div>
              ) : viewMode === 'packages' ? (
                <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {pagedArtifactsQuery.isError ? (
                    <ErrorState compact error={pagedArtifactsQuery.error} onRetry={() => void pagedArtifactsQuery.refetch()} />
                  ) : pagedArtifactsQuery.isLoading && components.length === 0 ? (
                    <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('common.loading')}
                    </div>
                  ) : components.length === 0 ? (
                    <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('browser.noMatches')}
                    </div>
                  ) : (
                    components.map((art) => (
                      <ArtifactComponentGroup
                        key={JSON.stringify([art.namespace, art.name])}
                        component={art}
                        locatedVersion={sameComponent(art) ? activeVersion : undefined}
                        renderVersion={(v) => (
                          <VersionRow key={v.id} version={v} selected={activeVersion?.id === v.id}
                            onSelect={() => openVersion(v)} />
                        )}
                      />
                    ))
                  )}
                </div>
              ) : (
                <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {pagedAssetsQuery.isError ? (
                    <ErrorState compact error={pagedAssetsQuery.error} onRetry={() => void pagedAssetsQuery.refetch()} />
                  ) : pagedAssetsQuery.isLoading && pagedAssets.length === 0 ? (
                    <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('common.loading')}
                    </div>
                  ) : pagedAssets.length === 0 ? (
                    <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('browser.noMatches')}
                    </div>
                  ) : (
                    pagedAssets.map((a) => {
                      const active = selectedPath === a.path;
                      return (
                        <button
                          key={a.id}
                          type="button"
                          onClick={() => selectAssetPath(a.path)}
                          ref={active ? selectedListButton : undefined}
                          aria-current={active ? 'true' : undefined}
                          className="flex w-full cursor-pointer items-center justify-between gap-3 px-4 py-2.5 text-left text-xs transition-colors hover:bg-[var(--bg-hover)]"
                          style={{
                            borderColor: 'var(--border-subtle)',
                            backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                          }}
                        >
                          <div className="min-w-0 flex-1">
                            <div className="truncate font-mono font-medium" style={{ color: 'var(--text-primary)' }} title={a.path}>
                              {a.path}
                            </div>
                            <div className="mt-0.5 flex items-center gap-2 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                              <AssetRoleLabel role={a.role} />
                              <span>{a.uploader || '—'}</span>
                              <span>·</span>
                              <span className="tabular-nums">{formatBytes(a.sizeBytes)}</span>
                              <span>·</span>
                              <span className="tabular-nums">{a.downloadCount} ↓</span>
                            </div>
                          </div>
                          {showFilteredEvidence && (
                            <AssetEvidenceBadges
                              status={filteredEvidence.get(assetEvidenceKey(a))}
                              lookupFailed={pagedAssetsQuery.data?.evidenceUnavailable}
                            />
                          )}
                          <ChevronRight className="h-3.5 w-3.5 shrink-0 opacity-50" />
                        </button>
                      );
                    })
                  )}
                </div>
              )}
            </div>

            {/* Server-side Pagination Footer for List/Filtered/Packages modes */}
            {(viewMode === 'list' || isFiltered) && pagedAssetsTotal > LIST_PAGE_SIZE && (
              <PaginationFooter
                offset={listOffset}
                limit={LIST_PAGE_SIZE}
                total={pagedAssetsTotal}
                onChange={setListOffset}
              />
            )}
            {viewMode === 'packages' && pagedArtifactsTotal > LIST_PAGE_SIZE && (
              <PaginationFooter
                offset={pkgOffset}
                limit={LIST_PAGE_SIZE}
                total={pagedArtifactsTotal}
                onChange={setPkgOffset}
              />
            )}
          </div>

          {/* Right Rich Asset Inspector Pane */}
          <div className="min-h-0 overflow-y-auto lg:col-span-7">
            {viewMode === 'packages' && activeVersion && (
              <VersionFiles key={activeVersion.id} repoId={repo.id} version={activeVersion}
                locatedAsset={locatedArtifact?.id === activeVersion.id ? locatedDetail?.asset : undefined}
                selectedPath={selectedPath} onSelect={selectAssetPath} />
            )}
            {(!activeVersion || viewMode !== 'packages' || selectedPath) && inspector}
          </div>
        </div>
      )}
    </div>
  );
}

/**
 * Lazily loads a single directory level from GET /api/v1/repositories/{id}/assets/tree
 * with cursor-based "Load more" pagination for huge directories.
 */
function LazyTreeLevel({
  repoId,
  prefix,
  depth,
  treeGeneration,
  canDirectoryDelete,
  onRequestDeleteDir,
  selectedPath,
  onSelectPath,
  showAssetEvidence,
}: {
  repoId: string;
  prefix: string;
  depth: number;
  treeGeneration: number;
  canDirectoryDelete: boolean;
  onRequestDeleteDir: (dir: AssetTreeDirectory) => void;
  selectedPath: string;
  onSelectPath: (path: string) => void;
  showAssetEvidence: boolean;
}) {
  const { t } = useI18n();
  const focus = selectedPath.startsWith(prefix) ? selectedPath : '';
  const treeQuery = useInfiniteQuery({
    queryKey: ['repository', repoId, 'tree', prefix, treeGeneration, showAssetEvidence],
    initialPageParam: '',
    queryFn: async ({ pageParam, signal }) =>
      unwrap(
        await browseRepositoryTree({
          path: { id: repoId },
          query: {
            prefix: prefix || undefined,
            order: 'version',
            limit: TREE_PAGE_SIZE,
            cursor: pageParam || undefined,
            includeEvidence: showAssetEvidence || undefined,
          },
          signal,
        }),
      ),
    getNextPageParam: (page: AssetTreeResponse) => (page.hasMore ? page.nextCursor || undefined : undefined),
  });

  const pages = treeQuery.data?.pages ?? [];
  const dirs = pages.flatMap((page) => page.directories ?? []);
  const focusVisible = dirs.some((dir) => focus.startsWith(dir.prefix)) || pages.some((page) => page.files?.some((file) => file.path === focus));
  // Use an independent bounded locator only when a deep link lies outside
  // the loaded pages. Clicking a normal row must not reset pagination.
  const locateQuery = useQuery({
    queryKey: ['repository', repoId, 'tree-focus', prefix, focus, treeGeneration, showAssetEvidence],
    enabled: Boolean(treeQuery.data && focus && !focusVisible),
    queryFn: async ({ signal }) => unwrap(await browseRepositoryTree({
      path: { id: repoId },
      query: { prefix: prefix || undefined, order: 'version', focus, limit: 1, includeEvidence: showAssetEvidence || undefined },
      signal,
    })),
  });

  if (treeQuery.isLoading) {
    return (
      <div
        className="flex items-center gap-1.5 py-1.5 text-[11px]"
        style={{ paddingLeft: `${depth * 14 + 24}px`, color: 'var(--text-muted)' }}
      >
        <Loader2 className="h-3 w-3 animate-spin" />
        <span>{t('common.loading')}</span>
      </div>
    );
  }

  if (treeQuery.isError && !treeQuery.data) {
    return (
      <div className="px-3 py-1.5 text-xs" style={{ color: 'var(--status-danger-text)' }}>
        {treeQuery.error.message}
      </div>
    );
  }

  const focusedFilePage = locateQuery.data;
  const extraDir = !focusVisible ? locateQuery.data?.focusedDirectory : undefined;
  const extraFile = !focusVisible ? focusedFilePage?.focusedFile : undefined;

  return (
    <div>
      {(extraDir || extraFile) && <div className="border-b border-[var(--border-subtle)] pb-1 mb-1"><div className="text-[10px] text-[var(--text-muted)] px-4 py-1">{t("browser.locatedOutsidePage")}</div>
        {extraDir && <LazyTreeDirNode repoId={repoId} dir={extraDir} depth={depth} treeGeneration={treeGeneration} canDirectoryDelete={canDirectoryDelete} onRequestDeleteDir={onRequestDeleteDir} selectedPath={selectedPath} onSelectPath={onSelectPath} showAssetEvidence={showAssetEvidence} />}
        {extraFile && focusedFilePage && <TreeFileRows page={{...focusedFilePage,files:[extraFile]}} depth={depth} selectedPath={selectedPath} onSelectPath={onSelectPath} showAssetEvidence={showAssetEvidence} />}
      </div>}
      {dirs.map((dir) => (
        <LazyTreeDirNode
          key={dir.prefix}
          repoId={repoId}
          dir={dir}
          depth={depth}
          treeGeneration={treeGeneration}
          canDirectoryDelete={canDirectoryDelete}
          onRequestDeleteDir={onRequestDeleteDir}
          selectedPath={selectedPath}
          onSelectPath={onSelectPath}
          showAssetEvidence={showAssetEvidence}
        />
      ))}

      {pages.map((page, index) => (
        <TreeFileRows
          key={pages[index - 1]?.nextCursor ?? ''}
          page={page}
          depth={depth}
          selectedPath={selectedPath}
          onSelectPath={onSelectPath}
          showAssetEvidence={showAssetEvidence}
        />
      ))}

      {treeQuery.hasNextPage && (
        <button
          type="button"
          onClick={() => void treeQuery.fetchNextPage()}
          disabled={treeQuery.isFetching}
          className="mt-1 flex w-full cursor-pointer items-center gap-1.5 rounded-md py-1.5 text-left text-xs font-medium hover:bg-[var(--bg-hover)]"
          style={{ paddingLeft: `${depth * 14 + 26}px`, color: 'var(--accent-text)' }}
        >
          {treeQuery.isFetchingNextPage && <Loader2 className="h-3 w-3 animate-spin" />}
          <span>{t(treeQuery.isFetchNextPageError ? 'common.retry' : 'browser.loadMore')}</span>
        </button>
      )}
    </div>
  );
}

function TreeFileRows({
  page,
  depth,
  selectedPath,
  onSelectPath,
  showAssetEvidence,
}: {
  page: AssetTreeResponse;
  depth: number;
  selectedPath: string;
  onSelectPath: (path: string) => void;
  showAssetEvidence: boolean;
}) {
  const evidence = useAssetEvidenceByKey(page.evidence);
  return (page.files ?? []).map((asset) => {
    const active = selectedPath === asset.path;
    const shortName = asset.path.split('/').pop() ?? asset.path;
    return (
      <button
        key={asset.id}
        type="button"
        aria-current={active ? 'true' : undefined}
        onClick={() => onSelectPath(asset.path)}
        className="flex w-full cursor-pointer items-center gap-2 rounded-md py-1.5 pr-2.5 text-left text-xs transition-colors hover:bg-[var(--bg-hover)]"
        style={{
          paddingLeft: `${depth * 14 + 26}px`,
          backgroundColor: active ? 'var(--bg-active)' : 'transparent',
          color: active ? 'var(--text-primary)' : 'var(--text-secondary)',
        }}
      >
        <FileCode2
          className="h-3.5 w-3.5 shrink-0"
          style={{ color: active ? 'var(--accent)' : 'var(--text-muted)' }}
        />
        <span className="min-w-0 flex-1 truncate font-mono" title={asset.path}>
          {shortName}
        </span>
        <AssetRoleLabel role={asset.role} />
        {showAssetEvidence && (
          <AssetEvidenceBadges
            status={evidence.get(assetEvidenceKey(asset))}
            lookupFailed={page.evidenceUnavailable}
          />
        )}
        <span className="shrink-0 tabular-nums text-[10px]" style={{ color: 'var(--text-muted)' }}>
          {formatBytes(asset.sizeBytes)}
        </span>
      </button>
    );
  });
}

function assetEvidenceKey({ path, sha256 }: Pick<Asset, 'path' | 'sha256'>) {
  return JSON.stringify([path, sha256]);
}

function useAssetEvidenceByKey(evidence: AssetEvidenceStatusList | undefined) {
  return useMemo(
    () => new Map(evidence?.items?.map((status) => [assetEvidenceKey(status), status])),
    [evidence],
  );
}

const scanStatusLabels = {
  unscanned: 'sec.status.unscanned',
  pending: 'sec.status.pending',
  running: 'sec.status.running',
  completed: 'browser.scanCompleted',
  failed: 'browser.scanFailed',
} as const satisfies Record<AssetEvidenceStatus['scanStatus'], string>;

function AssetEvidenceBadges({
  status,
  lookupFailed,
}: {
  status?: AssetEvidenceStatus;
  lookupFailed?: boolean;
}) {
  const { t } = useI18n();
  if (lookupFailed) {
    return (
      <span className="shrink-0 text-[10px]" style={{ color: 'var(--status-danger-text)' }}>
        {t('browser.evidenceQueryFailed')}
      </span>
    );
  }

  if (!status) {
    return (
      <span className="shrink-0 text-[10px]" style={{ color: 'var(--text-muted)' }}>
        {t('browser.evidenceUnavailable')}
      </span>
    );
  }

  const hasRisk = status.scanStatus === 'completed' && (status.criticalCount > 0 || status.highCount > 0);
  const scanLabel = t(hasRisk ? 'browser.scanHighRisk' : scanStatusLabels[status.scanStatus]);
  return (
    <span className="flex shrink-0 items-center gap-1.5 text-[10px]">
      {status.verifiedSignature && (
        <span className="inline-flex items-center gap-0.5" style={{ color: 'var(--status-success-text)' }}>
          <ShieldCheck className="h-3 w-3" aria-hidden="true" />
          {t('browser.signatureVerified')}
        </span>
      )}
      <span
        className="inline-flex items-center gap-0.5"
        style={{ color: hasRisk || status.scanStatus === 'failed' ? 'var(--status-danger-text)' : 'var(--text-muted)' }}
      >
        {hasRisk && <ShieldAlert className="h-3 w-3" aria-hidden="true" />}
        {scanLabel}
      </span>
    </span>
  );
}

function LazyTreeDirNode({
  repoId,
  dir,
  depth,
  treeGeneration,
  canDirectoryDelete,
  onRequestDeleteDir,
  selectedPath,
  onSelectPath,
  showAssetEvidence,
}: {
  repoId: string;
  dir: AssetTreeDirectory;
  depth: number;
  treeGeneration: number;
  canDirectoryDelete: boolean;
  onRequestDeleteDir: (dir: AssetTreeDirectory) => void;
  selectedPath: string;
  onSelectPath: (path: string) => void;
  showAssetEvidence: boolean;
}) {
  const { t } = useI18n();
  const toast = useToast();
  // Auto-expand the branch leading to the currently selected path (e.g. deep-link from Global Search).
  const compactPrefix = dir.compactPrefix ?? dir.prefix;
  const compactSuffix = compactPrefix.slice(dir.prefix.length).replace(/\/$/, '');
  const isAncestor = selectedPath.startsWith(compactPrefix);
  const [expanded, setExpanded] = useState(isAncestor);
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (isAncestor) setExpanded(true);
  }, [isAncestor]);

  useEffect(() => {
    if (!menuOpen) return;
    const handlePointerDown = (e: MouseEvent) => {
      if (menuRef.current && !menuRef.current.contains(e.target as Node)) {
        setMenuOpen(false);
      }
    };
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMenuOpen(false);
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [menuOpen]);

  const handleCopyPrefix = async () => {
    setMenuOpen(false);
    const ok = await copyToClipboard(compactPrefix);
    if (ok) {
      toast.success(t('common.copied'), { durationMs: 2000 });
    } else {
      toast.error(t('toast.copyFailed'));
    }
  };

  return (
    <div>
      <div className="group relative flex items-center rounded-md transition-colors hover:bg-[var(--bg-hover)]">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 py-1.5 pr-1.5 text-left text-xs"
          style={{ paddingLeft: `${depth * 14 + 8}px`, color: 'var(--text-secondary)' }}
        >
          {expanded ? (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 opacity-60" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 opacity-60" />
          )}
          {expanded ? (
            <FolderOpen className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
          ) : (
            <Folder className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
          )}
          <span className="min-w-0 flex-1 truncate font-mono font-medium" title={compactPrefix}>
            {compactSuffix ? dir.name + '/' + compactSuffix : dir.name}
          </span>
          <span className="tabular-nums text-[10px]" style={{ color: 'var(--text-muted)' }}>
            {dir.itemCount}
          </span>
        </button>

        {canDirectoryDelete && <button type="button"
          aria-label={t('dirDelete.deleteNamed', { path: compactPrefix })}
          title={t('dirDelete.actionDelete')}
          onClick={() => onRequestDeleteDir({ ...dir, prefix: compactPrefix })}
          className="shrink-0 rounded p-1 text-[var(--text-muted)] transition-opacity hover:bg-[var(--status-danger-bg)] hover:text-[var(--status-danger-text)] focus-visible:opacity-100 group-hover:opacity-100 [@media(hover:hover)]:opacity-0">
          <Trash2 className="h-3.5 w-3.5" />
        </button>}
        <div ref={menuRef} className="relative mr-1 shrink-0">
            <button
              type="button"
              aria-label={t('dirDelete.menuLabel')}
              aria-haspopup="menu"
              aria-expanded={menuOpen}
              title={t('dirDelete.menuLabel')}
              onClick={(e) => {
                e.stopPropagation();
                setMenuOpen((prev) => !prev);
              }}
              className={`cursor-pointer rounded p-1 transition-opacity hover:bg-[var(--bg-active)] ${
                menuOpen ? 'opacity-100' : 'opacity-65 group-hover:opacity-100 focus:opacity-100'
              }`}
              style={{ color: 'var(--text-muted)' }}
            >
              <MoreHorizontal className="h-3.5 w-3.5" />
            </button>

            {menuOpen && (
              <div
                role="menu"
                className="lin-popover absolute top-full right-0 z-30 mt-1 min-w-40 overflow-hidden rounded-lg p-1 text-xs"
              >
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => void handleCopyPrefix()}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-left transition-colors hover:bg-[var(--bg-hover)]"
                  style={{ color: 'var(--text-secondary)' }}
                >
                  <Copy className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--text-muted)' }} />
                  <span>{t('dirDelete.actionCopyPrefix')}</span>
                </button>
                {canDirectoryDelete && <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMenuOpen(false);
                    onRequestDeleteDir({ ...dir, prefix: compactPrefix });
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-left font-medium transition-colors hover:bg-[var(--status-danger-bg)]"
                  style={{ color: 'var(--status-danger-text)' }}
                >
                  <Trash2 className="h-3.5 w-3.5 shrink-0" />
                  <span>{t('dirDelete.actionDelete')}</span>
                </button>}
              </div>
            )}
          </div>
      </div>
      {expanded && (
        <LazyTreeLevel
          repoId={repoId}
          prefix={compactPrefix}
          depth={depth + 1}
          treeGeneration={treeGeneration}
          canDirectoryDelete={canDirectoryDelete}
          onRequestDeleteDir={onRequestDeleteDir}
          selectedPath={selectedPath}
          onSelectPath={onSelectPath}
          showAssetEvidence={showAssetEvidence}
        />
      )}
    </div>
  );
}

function VersionRow({ version, selected, onSelect }: { version: Artifact; selected: boolean; onSelect: () => void }) {
  const ref = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (selected) ref.current?.scrollIntoView?.({ block: 'nearest' });
  }, [selected]);
  return (
    <button type="button" ref={ref} aria-current={selected ? 'true' : undefined}
      onClick={onSelect} title={version.version}
      className="flex w-full items-center gap-2 rounded px-3 py-2 text-left text-xs hover:bg-[var(--bg-hover)]"
      style={{ backgroundColor: selected ? 'var(--bg-active)' : undefined }}>
      <Layers className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
      <span className="min-w-0 flex-1 truncate font-mono font-medium">{version.version || '—'}</span>
      {version.updatedAt && <span className="shrink-0 text-[10px] tabular-nums text-[var(--text-muted)]">{formatDate(version.updatedAt)}</span>}
    </button>
  );
}

function PaginationFooter({
  offset,
  limit,
  total,
  onChange,
}: {
  offset: number;
  limit: number;
  total: number;
  onChange: (nextOffset: number) => void;
}) {
  const { t } = useI18n();
  return (
    <div
      className="flex shrink-0 items-center justify-between border-t px-4 py-2 text-[11px]"
      style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)', color: 'var(--text-muted)' }}
    >
      <span className="tabular-nums">
        {offset + 1}–{Math.min(offset + limit, total)} / {total}
      </span>
      <div className="flex items-center gap-1.5">
        <Button size="sm" variant="secondary" disabled={offset === 0} onClick={() => onChange(Math.max(0, offset - limit))}>
          {t('search.prev')}
        </Button>
        <Button size="sm" variant="secondary" disabled={offset + limit >= total} onClick={() => onChange(offset + limit)}>
          {t('search.next')}
        </Button>
      </div>
    </div>
  );
}

function AssetInspectorPane({
  canExplainRetention,
  repo,
  detail,
  assessmentRepositoryId,
  canDelete,
  deleting,
  onDelete,
  onSelectSibling,
  hideSiblings = false,
  hideUsage = false,
}: {
  repo: Pick<Repository, 'id' | 'type' | 'anonymousRead' | 'format'>;
  canExplainRetention: boolean;
  detail: AssetDetailResponse;
  assessmentRepositoryId?: string;
  canDelete: boolean;
  deleting: boolean;
  onDelete: () => void;
  onSelectSibling: (path: string) => void;
  hideSiblings?: boolean;
  hideUsage?: boolean;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [copiedUsage, setCopiedUsage] = useState(false);
  const snippets = (detail.usageSnippets ?? []).filter((snippet) => !hideUsage || snippet.title !== 'docker pull');
  const [selectedSnippetIdx, setSelectedSnippetIdx] = useState(0);
  const assessmentQuery = useQuery({
    queryKey: buildAssetSbomQueryKey(detail.asset.id, assessmentRepositoryId, 'cyclonedx'),
    enabled: Boolean(assessmentRepositoryId),
    retry: false,
    queryFn: async () => unwrap(await getAssetSbom({ path: { id: detail.asset.id },
      query: { repositoryId: assessmentRepositoryId, format: 'cyclonedx' } })),
  });

  useEffect(() => {
    setSelectedSnippetIdx(0);
  }, [detail.asset.path]);

  const activeSnippet = snippets[selectedSnippetIdx] ?? snippets[0];
  const siblings = (detail.siblingAssets ?? []).filter((s) => s.path !== detail.asset.path);
  const duplicateNames = duplicateFilenames(siblings);
  const attrs = isRecord(detail.artifact?.attributes) ? detail.artifact.attributes : null;
  const descriptionText =
    attrs && typeof attrs.description === 'string' && attrs.description.trim() !== ''
      ? attrs.description.trim()
      : '';

  const copyUsage = async (content: string) => {
    const ok = await copyToClipboard(content);
    if (ok) {
      setCopiedUsage(true);
      toast.success(t('common.copied'), { durationMs: 2000 });
      window.setTimeout(() => setCopiedUsage(false), 1500);
    } else {
      toast.error(t('toast.copyFailed'));
    }
  };

  const filename = detail.filename || detail.asset.path.split('/').at(-1) || detail.asset.path;

  const originLabel =
    detail.asset.origin === 'proxy_cache'
      ? t('inspector.originProxy')
      : detail.asset.origin === 'migration'
        ? t('inspector.originMigration')
        : t('inspector.originUpload');

  const checksums = [
    { label: 'SHA-256', value: detail.asset.sha256 },
    { label: 'SHA-512', value: detail.asset.sha512 },
    { label: 'SHA-1', value: detail.asset.sha1 },
    { label: 'MD5', value: detail.asset.md5 },
  ].filter((c) => Boolean(c.value));

  const sec = detail.security;
  const license = assessmentRepositoryId ? assessmentQuery.data?.license : sec.license;
  const hasSecurityInfo =
    Boolean(sec.latestScanStatus) || sec.sbomCount > 0 || sec.verifiedSignatures > 0 || sec.quarantined || Boolean(license);

  return (
    <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
      {/* Header */}
      <div className="space-y-2.5 px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 flex-1 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <FormatIcon format={detail.format} size="md" />
              <h2 className="min-w-0 font-mono text-sm font-semibold [overflow-wrap:anywhere]" style={{ color: 'var(--text-primary)' }}>
                {detail.format === 'gitlfs' ? <span title={filename}>{filename.slice(0, 12)}…{filename.slice(-8)}</span> : filename}
              </h2>
              {detail.format === 'gitlfs' && <CopyButton value={filename} />}
              <span
                className="rounded border px-1.5 py-0.5 text-[10px] font-medium"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
              >
                {originLabel}
              </span>
            </div>

            <div className="flex flex-wrap items-center gap-1 font-mono text-[11px]" style={{ color: 'var(--text-muted)' }}>
              <span className="break-all">{detail.asset.path}</span>
              <CopyButton value={detail.asset.path} />
            </div>

            {detail.artifact && !fileOnly(detail.format) && (
              <div className="flex flex-wrap items-center gap-1.5 pt-0.5 text-xs">
                <span
                  className="inline-flex max-w-full flex-wrap items-center gap-1 break-all rounded border px-2 py-0.5 font-mono text-[11px]"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-primary)' }}
                >
                  {detail.artifact.namespace && (
                    <span style={{ color: 'var(--text-muted)' }}>{detail.artifact.namespace} /</span>
                  )}
                  <span className="font-semibold">{detail.artifact.name}</span>
                  {detail.artifact.version && (
                    <span style={{ color: 'var(--accent-text)' }}>{detail.format === 'huggingface' ? t(/^[0-9a-f]{40}$/i.test(detail.artifact.version) ? 'inspector.commit' : 'inspector.revision') + ' ' : '@'}{detail.artifact.version}</span>
                  )}
                </span>
                {detail.format === 'oci' && detail.artifact.version === 'latest' && <span className="text-[var(--text-muted)]">{t('inspector.alias')}</span>}
              </div>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            {detail.downloadPath && <CopyButton
              value={new URL(detail.downloadPath, window.location.origin).href}
              label={t('search.copyUrl')}
            />}
            <AssetDownloadLink path={detail.downloadPath} filename={filename} authenticated={!repo.anonymousRead}
              manifest={repo.format === 'oci' && Boolean(parseOciTagPath(detail.asset.path))} />
            {canDelete && (
              <Button size="sm" variant="danger" disabled={deleting} onClick={onDelete}>
                <Trash2 className="h-3.5 w-3.5" />
                {t(repo.format === 'oci' && parseOciTagPath(detail.asset.path) ? 'oci.deleteTag' : 'common.delete')}
              </Button>
            )}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-[var(--text-secondary)]">
          {canExplainRetention && <AssetRetentionDecision sha256={detail.asset.sha256} key={detail.asset.id} id={repo.id} path={detail.asset.path} name={detail.repoName} />}
          <span className="font-medium">{formatBytes(detail.asset.sizeBytes)}</span>
          <span>{t('inspector.updatedAt')} {formatDate(detail.asset.updatedAt)}</span>
          {detail.asset.role && !fileOnly(detail.format) && <span>{t(`role.${detail.asset.role}`)}</span>}
          {detail.aliases?.length ? <span className="break-all">{t('inspector.aliases')} <code>{detail.aliases.join(', ')}</code></span> : null}
          {typeof detail.withdrawn === 'boolean' && <span className={detail.withdrawn ? 'text-[var(--status-warning-text)]' : undefined}>{t(detail.withdrawn ? 'inspector.withdrawn' : 'inspector.published')}</span>}
          {detail.requiredSdk && <span className="break-all">{t('inspector.requiredSdk')} <code>{detail.requiredSdk}</code></span>}
          {detail.dependencyNames?.length ? <span className="break-all">{t('inspector.dependencies')} <code>{detail.dependencyNames.join(', ')}</code></span> : null}
          {attrs && ['kind', 'provider', 'os', 'arch', 'architecture', 'platform', 'python', 'abi', 'epoch', 'subdir', 'build', 'buildNumber', 'rrev', 'pkgId', 'prev', 'requiresPython'].map((key) => {
            const value = attrs[key];
            return (typeof value === 'string' && value || typeof value === 'number') ?
              <span key={key} className="max-w-full break-all">{formatAttrLabel(key)} <code>{value}</code></span> : null;
          })}
        </div>
        {!hasSecurityInfo && <p className="text-[11px] text-[var(--text-muted)]">{t('inspector.noEvidence')}</p>}

        {descriptionText && (
          <p className="text-xs leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
            {descriptionText}
          </p>
        )}

        {hasSecurityInfo && (
          <div className="flex flex-wrap items-center gap-1.5 pt-1">
            {license && <LicenseOutcomeBadge outcome={license.outcome} />}
            {sec.quarantined && (
              <span
                className="inline-flex items-center gap-1 rounded border px-2 py-0.5 text-[11px] font-medium"
                style={{
                  borderColor: 'var(--status-danger-border)',
                  backgroundColor: 'var(--status-danger-bg)',
                  color: 'var(--status-danger-text)',
                }}
              >
                <ShieldAlert className="h-3 w-3" />
                {t('inspector.quarantined')}
                {sec.quarantineReason ? ` · ${sec.quarantineReason}` : ''}
              </span>
            )}
            {sec.verifiedSignatures > 0 && (
              <span
                className="inline-flex items-center gap-1 rounded border px-2 py-0.5 text-[11px] font-medium"
                style={{
                  borderColor: 'var(--status-success-border)',
                  backgroundColor: 'var(--status-success-bg)',
                  color: 'var(--status-success-text)',
                }}
              >
                <ShieldCheck className="h-3 w-3" />
                {t('inspector.verifiedSigs', { count: sec.verifiedSignatures })}
              </span>
            )}
            {sec.latestScanStatus && (
              <span
                className="inline-flex items-center gap-1.5 rounded border px-2 py-0.5 font-mono text-[11px]"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
              >
                <span>
                  {t('inspector.scanStatus')}:{' '}
                  {sec.latestScanStatus === 'unscanned'
                    ? t('sec.status.unscanned')
                    : sec.latestScanStatus === 'pending'
                      ? t('sec.status.pending')
                      : sec.latestScanStatus === 'running'
                        ? t('sec.status.running')
                        : sec.latestScanStatus === 'completed'
                          ? t('sec.status.completed')
                          : sec.latestScanStatus === 'failed'
                            ? t('sec.status.failed')
                            : sec.latestScanStatus}
                </span>
                {sec.criticalCount > 0 && <span style={{ color: 'var(--status-danger-text)' }}>C:{sec.criticalCount}</span>}
                {sec.highCount > 0 && <span style={{ color: 'var(--status-warning-text)' }}>H:{sec.highCount}</span>}
                {sec.mediumCount > 0 && <span>M:{sec.mediumCount}</span>}
                {sec.lowCount > 0 && <span>L:{sec.lowCount}</span>}
              </span>
            )}
            {sec.sbomCount > 0 && (
              <span
                className="inline-flex items-center rounded border px-2 py-0.5 text-[11px]"
                style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-secondary)' }}
              >
                SBOM × {sec.sbomCount}
              </span>
            )}
          </div>
        )}
        {license && <LicenseTerms terms={license.licenseExpressions ?? []} />}
      </div>

      {/* Usage Snippets */}
      {snippets.length > 0 && activeSnippet && (
        <section className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
          <div className="mb-2.5 flex flex-wrap items-center justify-between gap-2">
            <h3 className="flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
              <Terminal className="h-3.5 w-3.5" />
              {t('inspector.usageTitle')}
            </h3>
            <div className="flex flex-wrap items-center gap-2">
              {snippets.length > 1 && snippets.length <= 4 ? (
                <div
                  className="inline-flex rounded-md border p-0.5"
                  style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
                >
                  {snippets.map((s, idx) => {
                    const active = idx === selectedSnippetIdx;
                    return (
                      <button
                        key={s.title}
                        type="button"
                        onClick={() => setSelectedSnippetIdx(idx)}
                        className="h-6 cursor-pointer rounded px-2 text-[11px] font-medium transition-colors"
                        style={{
                          backgroundColor: active ? 'var(--bg-surface)' : 'transparent',
                          color: active ? 'var(--text-primary)' : 'var(--text-muted)',
                        }}
                      >
                        {s.title}
                      </button>
                    );
                  })}
                </div>
              ) : snippets.length > 4 ? (
                <AppSelect
                  value={String(selectedSnippetIdx)}
                  onValueChange={(v) => setSelectedSnippetIdx(Number(v) || 0)}
                  options={snippets.map((s, idx) => ({ value: String(idx), label: s.title }))}
                  className="w-48"
                />
              ) : null}
              <Button size="sm" variant="secondary" onClick={() => void copyUsage(activeSnippet.content)}>
                {copiedUsage ? (
                  <>
                    <Check className="h-3.5 w-3.5" style={{ color: 'var(--status-success-base)' }} />
                    {t('common.copied')}
                  </>
                ) : (
                  <>
                    <Copy className="h-3.5 w-3.5" />
                    {t('common.copy')}
                  </>
                )}
              </Button>
            </div>
          </div>

          {activeSnippet.description && (
            <p className="mb-2 text-xs" style={{ color: 'var(--text-muted)' }}>
              {activeSnippet.description}
            </p>
          )}
          <pre
            className="overflow-x-auto rounded-md border p-3 font-mono text-xs leading-relaxed"
            style={{ backgroundColor: 'var(--bg-code)', borderColor: 'var(--border-subtle)', color: 'var(--text-code)' }}
          >
            {activeSnippet.content}
          </pre>
        </section>
      )}

      {/* Checksums */}
      <section className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <h3 className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
          {t('inspector.checksumsTitle')}
        </h3>
        <div className="space-y-1.5">
          {checksums.map((cs) => (
            <div
              key={cs.label}
              className="flex items-start justify-between gap-3 rounded-md border px-3 py-2 text-xs"
              style={{ backgroundColor: 'var(--bg-subtle)', borderColor: 'var(--border-subtle)' }}
            >
              <span className="w-16 shrink-0 font-mono text-[11px] font-medium" style={{ color: 'var(--text-muted)' }}>
                {cs.label}
              </span>
              <span className="min-w-0 flex-1 break-all font-mono text-[11px]" style={{ color: 'var(--text-primary)' }}>
                {cs.value}
              </span>
              <CopyButton value={cs.value} />
            </div>
          ))}
        </div>
      </section>

      {/* Summary & Provenance */}
      <section className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
        <h3 className="mb-3 text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
          {t('inspector.summaryTitle')}
        </h3>
        <dl className="grid grid-cols-1 gap-x-6 gap-y-2.5 text-xs sm:grid-cols-2">
          <MetaRow label={t('inspector.repo')} value={`${detail.repoName} (${detail.format})`} mono />
          <MetaRow
            label={t('inspector.uploader')}
            value={
              <span className="inline-flex items-center gap-1.5">
                <UserIcon className="h-3 w-3 opacity-60" />
                <span>{detail.asset.uploader || '—'}</span>
              </span>
            }
          />
          <MetaRow label={t('inspector.uploaderIp')} value={detail.asset.uploaderIp || '—'} mono />
          <MetaRow
            label={t('inspector.downloads')}
            value={
              <span className="tabular-nums">
                {detail.asset.downloadCount.toLocaleString()}
                {detail.asset.lastDownloadedAt && (
                  <span className="ml-1.5" style={{ color: 'var(--text-muted)' }}>
                    ({formatDate(detail.asset.lastDownloadedAt)})
                  </span>
                )}
              </span>
            }
          />
          <MetaRow
            label={t('inspector.size')}
            value={`${formatBytes(detail.asset.sizeBytes)} (${detail.asset.sizeBytes.toLocaleString()} bytes)`}
            mono
          />
          <MetaRow label={t('inspector.contentType')} value={detail.asset.contentType} mono />
          <MetaRow label={t('inspector.createdAt')} value={formatDate(detail.asset.createdAt)} />
          <MetaRow label={t('inspector.updatedAt')} value={formatDate(detail.asset.updatedAt)} />
        </dl>
      </section>

      <AssetSbomSection key={detail.asset.id} assetId={detail.asset.id} filename={detail.filename || detail.asset.path} repo={repo}
        assessmentRepositoryId={assessmentRepositoryId} fallbackLicense={sec.license} />

      <AssetPropertiesSection
        repoId={detail.asset.repoId || repo.id}
        assetId={detail.asset.id}
        canEdit={canDelete}
      />

      {/* Structured Attributes */}
      {attrs && Object.keys(attrs).length > 0 && (
        <section className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
          <h3 className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
            {t('inspector.attributesTitle')}
          </h3>
          <dl className="divide-y rounded-md border text-xs" style={{ borderColor: 'var(--border-subtle)' }}>
            {Object.entries(attrs)
              .filter(([, val]) => val !== null && val !== undefined && val !== '')
              .map(([k, val]) => (
                <div key={k} className="grid grid-cols-1 gap-1 px-3 py-2 sm:grid-cols-12 sm:gap-3" style={{ borderColor: 'var(--border-subtle)' }}>
                  <dt className="font-mono text-[11px] capitalize sm:col-span-4" style={{ color: 'var(--text-muted)' }}>
                    {formatAttrLabel(k)}
                  </dt>
                  <dd className="min-w-0 break-words sm:col-span-8" style={{ color: 'var(--text-primary)' }}>
                    <AttributeValue value={val} />
                  </dd>
                </div>
              ))}
          </dl>
        </section>
      )}

      {/* Sibling Files */}
      {!hideSiblings && siblings.length > 0 && (
        <section className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
          <h3 className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
            {t('inspector.siblingsTitle')} ({siblings.length})
          </h3>
          <div className="flex flex-wrap gap-1.5">
            {siblings.map((sib) => {
              const leaf = sib.path.split('/').pop() ?? sib.path;
              const label = leaf === filename || duplicateNames.has(leaf) ? sib.path : leaf;
              return (
                <button
                  key={sib.id}
                  type="button"
                  onClick={() => onSelectSibling(sib.path)}
                  className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-[11px] transition-colors hover:bg-[var(--bg-hover)]"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-primary)' }}
                >
                  <FileCode2 className="h-3 w-3 opacity-60" />
                  <span className="min-w-0 break-all">{label}</span>
                  <AssetRoleLabel role={sib.role} />
                  <span style={{ color: 'var(--text-muted)' }}>({formatBytes(sib.sizeBytes)})</span>
                </button>
              );
            })}
          </div>
        </section>
      )}
    </div>
  );
}

function MetaRow({ label, value, mono = false }: { label: string; value: React.ReactNode; mono?: boolean }) {
  return (
    <div>
      <dt className="text-[11px]" style={{ color: 'var(--text-muted)' }}>{label}</dt>
      <dd className={`mt-0.5 break-all ${mono ? 'font-mono text-[11px]' : ''}`} style={{ color: 'var(--text-primary)' }}>
        {value}
      </dd>
    </div>
  );
}

function AttributeValue({ value }: { value: unknown }) {
  if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') {
    return <span className="font-mono text-[11px]">{String(value)}</span>;
  }
  if (Array.isArray(value)) {
    if (value.length === 0) return <span style={{ color: 'var(--text-muted)' }}>—</span>;
    const allPrimitive = value.every(
      (item) => typeof item === 'string' || typeof item === 'number' || typeof item === 'boolean',
    );
    if (allPrimitive) {
      return (
        <div className="flex flex-wrap gap-1">
          {value.map((item, idx) => (
            <span
              key={idx}
              className="rounded border px-1.5 py-0.5 font-mono text-[11px]"
              style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)' }}
            >
              {String(item)}
            </span>
          ))}
        </div>
      );
    }
    return (
      <pre className="overflow-x-auto rounded border p-2 font-mono text-[11px]" style={{ backgroundColor: 'var(--bg-code)', borderColor: 'var(--border-subtle)', color: 'var(--text-code)' }}>
        {JSON.stringify(value, null, 2)}
      </pre>
    );
  }
  if (isRecord(value)) {
    return (
      <pre className="overflow-x-auto rounded border p-2 font-mono text-[11px]" style={{ backgroundColor: 'var(--bg-code)', borderColor: 'var(--border-subtle)', color: 'var(--text-code)' }}>
        {JSON.stringify(value, null, 2)}
      </pre>
    );
  }
  return <span style={{ color: 'var(--text-muted)' }}>—</span>;
}
