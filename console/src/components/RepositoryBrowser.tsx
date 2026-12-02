import { repositoryAssetPage } from '../lib/repositoryQueries';
import { useEffect, useId, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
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
  Asset,
  AssetDetailResponse,
  AssetEvidenceStatus,
  AssetEvidenceStatusList,
  AssetTreeDirectory,
  AssetTreeResponse,
  DirectoryDeleteResponse,
  Repository,
} from '../client/types.gen';
import { AssetPropertiesSection } from './AssetPropertiesSection';
import { AssetSbomSection } from './AssetSbomSection';
import { LicenseOutcomeBadge, LicenseTerms } from './licenses/LicenseControls';
import { buildAssetSbomQueryKey } from '../lib/m4Payloads';
import { DirectoryDeleteModal } from './DirectoryDeleteModal';
import { MultiFileUploadModal } from './MultiFileUploadModal';
import { Button } from './ui/Button';
import { CopyButton } from './ui/CopyButton';
import { FormatIcon } from './ui/FormatIcon';
import { TextInput } from './ui/Input';
import { AppSelect } from './ui/Select';
import { copyToClipboard } from '../lib/clipboard';
import { formatBytes, formatDate, getStoredToken, unwrap } from '../lib/api';
import { useI18n } from '../lib/i18n';
import { isPathWithinDirectoryPrefix } from '../lib/m3Payloads';
import { useToast } from './ui/Toast';

type ViewMode = 'tree' | 'packages' | 'list';

const TREE_PAGE_SIZE = 100;
const ARTIFACT_FILES_PAGE_SIZE = 200;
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
  initialUploadOpen = false,
  showAssetEvidence,
  onDeleteAsset,
  deletingAsset,
}: {
  repo: Repository;
  totalAssetCount: number;
  canWrite: boolean;
  canDirectoryDelete?: boolean;
  initialUploadOpen?: boolean;
  showAssetEvidence: boolean;
  onDeleteAsset: (path: string) => void;
  deletingAsset: boolean;
}) {
  const { t } = useI18n();
  const [searchParams, setSearchParams] = useSearchParams();
  const [viewMode, setViewMode] = useState<ViewMode>('tree');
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

  useEffect(() => {
    if (queryPath && queryPath !== selectedPath) {
      setSelectedPath(queryPath);
    }
  }, [queryPath]);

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
  const { queryKey: assetPageKey, staleTime } = repositoryAssetPage(repo.id, filter.trim(), listOffset);
  const pagedAssetsQuery = useQuery({
    queryKey: showFilteredEvidence ? ['repository', repo.id, 'assets-paged-evidence', filter.trim(), listOffset] : assetPageKey,
    staleTime,
    queryFn: async ({ signal }) =>
      unwrap(await listRepositoryAssets({
        path: { id: repo.id },
        query: {
          prefix: filter.trim() || undefined,
          limit: LIST_PAGE_SIZE,
          offset: listOffset,
          includeEvidence: showFilteredEvidence || undefined,
        },
        signal,
      })),
    enabled: Boolean(repo.id) && (viewMode === 'list' || isFiltered || !selectedPath),
  });

  // Server-side paginated logical artifacts query (used in Packages mode).
  const pagedArtifactsQuery = useQuery({
    queryKey: ['repository', repo.id, 'artifacts-paged', filter.trim(), pkgOffset],
    enabled: Boolean(repo.id) && viewMode === 'packages',
    queryFn: async () =>
      unwrap(
        await listRepositoryArtifacts({
          path: { id: repo.id },
          query: {
            q: filter.trim() || undefined,
            limit: LIST_PAGE_SIZE,
            offset: pkgOffset,
          },
        }),
      ),
  });

  // Auto-select first primary asset once on initial open when no ?path= is provided.
  useEffect(() => {
    if (selectedPath || didAutoSelectRef.current) return;
    const firstBatch = pagedAssetsQuery.data?.items ?? [];
    if (firstBatch.length === 0) return;
    const primary =
      firstBatch.find((a) => !/\.(sha1|sha256|sha512|md5|asc|sig)$/i.test(a.path)) ?? firstBatch[0];
    if (primary) {
      didAutoSelectRef.current = true;
      setSelectedPath(primary.path);
    }
  }, [selectedPath, pagedAssetsQuery.data]);

  const detailQuery = useQuery({
    queryKey: ['repository', repo.id, 'asset-detail', selectedPath],
    enabled: Boolean(repo.id) && Boolean(selectedPath),
    queryFn: async () =>
      unwrap(await getRepositoryAssetDetail({ path: { id: repo.id }, query: { path: selectedPath } })),
  });

  const pagedAssets = pagedAssetsQuery.data?.items ?? [];
  const filteredEvidence = useAssetEvidenceByKey(pagedAssetsQuery.data?.evidence);
  const pagedAssetsTotal = pagedAssetsQuery.data?.total ?? 0;
  const pagedArtifacts = pagedArtifactsQuery.data?.items ?? [];
  const pagedArtifactsTotal = pagedArtifactsQuery.data?.total ?? 0;
  const isReadOnlyHosted = repo.type === 'hosted' && repo.writePolicy === 'deny';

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
              { id: 'tree', label: t('browser.viewTree'), icon: FolderTree },
              { id: 'packages', label: t('browser.viewPackages'), icon: Package },
              { id: 'list', label: t('browser.viewList'), icon: List },
            ] as const
          ).map((opt) => {
            const Icon = opt.icon;
            const active = viewMode === opt.id;
            return (
              <button
                key={opt.id}
                type="button"
                onClick={() => {
                  setViewMode(opt.id);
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
          <TextInput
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
          />
          {canWrite && repo.type === 'hosted' && (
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

      {canWrite && repo.type === 'hosted' && !isReadOnlyHosted && (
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

      {totalAssetCount === 0 ? (
        <div className="px-6 py-16 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
          {t('repoDetail.noAssets')}
        </div>
      ) : (
        <div className="grid min-h-0 flex-1 grid-cols-1 overflow-hidden lg:grid-cols-12">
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
                    prefix=""
                    depth={0}
                    treeGeneration={treeGeneration}
                    canDirectoryDelete={canDirectoryDelete}
                    onRequestDeleteDir={setPendingDeleteDir}
                    selectedPath={selectedPath}
                    onSelectPath={selectAssetPath}
                    showAssetEvidence={showAssetEvidence}
                  />
                </div>
              ) : viewMode === 'packages' ? (
                <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {pagedArtifactsQuery.isLoading ? (
                    <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('common.loading')}
                    </div>
                  ) : pagedArtifacts.length === 0 ? (
                    <div className="px-6 py-10 text-center text-xs" style={{ color: 'var(--text-muted)' }}>
                      {t('browser.noMatches')}
                    </div>
                  ) : (
                    pagedArtifacts.map((art) => (
                      <LazyArtifactRow
                        key={art.id}
                        repoId={repo.id}
                        namespace={art.namespace}
                        name={art.name}
                        version={art.version}
                        updatedAt={art.updatedAt}
                        artifactId={art.id}
                        selectedPath={selectedPath}
                        onSelectPath={selectAssetPath}
                      />
                    ))
                  )}
                </div>
              ) : (
                <div className="divide-y" style={{ borderColor: 'var(--border-subtle)' }}>
                  {pagedAssetsQuery.isLoading ? (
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
            {!selectedPath ? (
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
                repo={repo}
                detail={detailQuery.data}
                assessmentRepositoryId={searchParams.get('licenseRepo') || undefined}
                canDelete={canWrite && repo.type === 'hosted'}
                deleting={deletingAsset}
                onDelete={() => onDeleteAsset(detailQuery.data.asset.path)}
                onSelectSibling={selectAssetPath}
              />
            ) : null}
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
  const treeQuery = useInfiniteQuery({
    queryKey: ['repository', repoId, 'tree', prefix, treeGeneration, showAssetEvidence],
    initialPageParam: '',
    queryFn: async ({ pageParam, signal }) =>
      unwrap(
        await browseRepositoryTree({
          path: { id: repoId },
          query: {
            prefix: prefix || undefined,
            limit: TREE_PAGE_SIZE,
            cursor: pageParam || undefined,
            includeEvidence: showAssetEvidence || undefined,
          },
          signal,
        }),
      ),
    getNextPageParam: (page: AssetTreeResponse) => (page.hasMore ? page.nextCursor || undefined : undefined),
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

  const pages = treeQuery.data?.pages ?? [];
  const dirs = pages.flatMap((page) => page.directories ?? []);

  return (
    <div>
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
  const isAncestor = selectedPath.startsWith(dir.prefix);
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
    const ok = await copyToClipboard(dir.prefix);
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
          <span className="min-w-0 flex-1 truncate font-mono font-medium" title={dir.prefix}>
            {dir.name}
          </span>
          <span className="tabular-nums text-[10px]" style={{ color: 'var(--text-muted)' }}>
            {dir.itemCount}
          </span>
        </button>

        {canDirectoryDelete && (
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
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setMenuOpen(false);
                    onRequestDeleteDir(dir);
                  }}
                  className="flex w-full cursor-pointer items-center gap-2 rounded-md px-2.5 py-1.5 text-left font-medium transition-colors hover:bg-[var(--status-danger-bg)]"
                  style={{ color: 'var(--status-danger-text)' }}
                >
                  <Trash2 className="h-3.5 w-3.5 shrink-0" />
                  <span>{t('dirDelete.actionDelete')}</span>
                </button>
              </div>
            )}
          </div>
        )}
      </div>
      {expanded && (
        <LazyTreeLevel
          repoId={repoId}
          prefix={dir.prefix}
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

function LazyArtifactRow({
  repoId,
  artifactId,
  namespace,
  name,
  version,
  updatedAt,
  selectedPath,
  onSelectPath,
}: {
  repoId: string;
  artifactId: string;
  namespace: string;
  name: string;
  version: string;
  updatedAt?: string;
  selectedPath: string;
  onSelectPath: (path: string) => void;
}) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState(false);
  const filesId = useId();

  const assetsQuery = useInfiniteQuery({
    queryKey: ['repository', repoId, 'artifact-assets', artifactId],
    enabled: expanded,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) =>
      unwrap(await listRepositoryAssets({
        path: { id: repoId },
        query: { artifactId, limit: ARTIFACT_FILES_PAGE_SIZE, offset: pageParam },
        signal,
      })),
    getNextPageParam: (page, _pages, offset) => {
      const pageSize = page.items?.length ?? 0;
      const nextOffset = offset + pageSize;
      return pageSize > 0 && nextOffset < page.total ? nextOffset : undefined;
    },
  });

  const matchingFiles = assetsQuery.data?.pages.flatMap((page) => page.items ?? []) ?? [];
  const totalFiles = assetsQuery.data?.pages.at(-1)?.total ?? 0;

  return (
    <div style={{ borderColor: 'var(--border-subtle)' }}>
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={filesId}
        onClick={() => setExpanded((v) => !v)}
        className="flex w-full cursor-pointer items-center justify-between gap-2 px-4 py-2.5 text-left text-xs transition-colors hover:bg-[var(--bg-hover)]"
      >
        <div className="flex min-w-0 items-center gap-2">
          {expanded ? (
            <ChevronDown className="h-3.5 w-3.5 shrink-0 opacity-60" />
          ) : (
            <ChevronRight className="h-3.5 w-3.5 shrink-0 opacity-60" />
          )}
          <Layers className="h-3.5 w-3.5 shrink-0" style={{ color: 'var(--accent)' }} />
          <div className="min-w-0">
            <div className="truncate font-mono">
              {namespace && <span style={{ color: 'var(--text-muted)' }}>{namespace}/</span>}
              <span className="font-medium" style={{ color: 'var(--text-primary)' }}>{name}</span>
            </div>
            {updatedAt && (
              <div className="tabular-nums text-[10px]" style={{ color: 'var(--text-muted)' }}>
                {formatDate(updatedAt)}
              </div>
            )}
          </div>
        </div>
        {version && (
          <span className="shrink-0 font-mono text-[11px] font-medium" style={{ color: 'var(--accent-text)' }}>
            @{version}
          </span>
        )}
      </button>
      <div id={filesId} hidden={!expanded} className="pb-2">
        {expanded && (
          <>
            {assetsQuery.isLoading ? (
              <div className="py-1.5 pl-9 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('common.loading')}
              </div>
            ) : assetsQuery.isError && !assetsQuery.data ? (
              <div className="py-1.5 pl-9 text-[11px]" style={{ color: 'var(--status-danger-text)' }}>
                {assetsQuery.error.message}
              </div>
            ) : matchingFiles.length === 0 ? (
              <div className="py-1.5 pl-9 text-[11px]" style={{ color: 'var(--text-muted)' }}>
                {t('browser.artifactNoAssets')}
              </div>
            ) : (
              matchingFiles.map((a) => {
                const active = selectedPath === a.path;
                const shortName = a.path.split('/').pop() ?? a.path;
                return (
                  <button
                    key={a.id}
                    type="button"
                    onClick={() => onSelectPath(a.path)}
                    className="flex w-full cursor-pointer items-center gap-2 py-1.5 pr-4 pl-9 text-left text-xs hover:bg-[var(--bg-hover)]"
                    style={{
                      backgroundColor: active ? 'var(--bg-active)' : 'transparent',
                      color: active ? 'var(--text-primary)' : 'var(--text-secondary)',
                    }}
                  >
                    <FileCode2 className="h-3.5 w-3.5 shrink-0" style={{ color: active ? 'var(--accent)' : 'var(--text-muted)' }} />
                    <span className="min-w-0 flex-1 truncate font-mono" title={a.path}>{shortName}</span>
                    <span className="tabular-nums text-[10px]" style={{ color: 'var(--text-muted)' }}>{formatBytes(a.sizeBytes)}</span>
                  </button>
                );
              })
            )}
            {matchingFiles.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 py-1.5 pr-4 pl-9 text-[11px]"
                style={{ color: 'var(--text-muted)' }}>
                <span role="status" className="tabular-nums">
                  {t('browser.artifactFileCount', { loaded: matchingFiles.length, total: totalFiles })}
                </span>
                {assetsQuery.hasNextPage && (
                  <Button
                    type="button"
                    size="sm"
                    variant="secondary"
                    disabled={assetsQuery.isFetching}
                    onClick={() => void assetsQuery.fetchNextPage()}
                  >
                    {assetsQuery.isFetchingNextPage ? t('common.loading')
                      : assetsQuery.isFetchNextPageError ? t('common.retry') : t('browser.loadMore')}
                  </Button>
                )}
                {assetsQuery.isFetchNextPageError && (
                  <span role="alert" style={{ color: 'var(--status-danger-text)' }}>
                    {assetsQuery.error.message}
                  </span>
                )}
              </div>
            )}
          </>
        )}
      </div>
    </div>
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
  repo,
  detail,
  assessmentRepositoryId,
  canDelete,
  deleting,
  onDelete,
  onSelectSibling,
}: {
  repo: Pick<Repository, 'id' | 'type' | 'anonymousRead'>;
  detail: AssetDetailResponse;
  assessmentRepositoryId?: string;
  canDelete: boolean;
  deleting: boolean;
  onDelete: () => void;
  onSelectSibling: (path: string) => void;
}) {
  const { t } = useI18n();
  const toast = useToast();
  const [copiedUsage, setCopiedUsage] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const snippets = detail.usageSnippets ?? [];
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

  const downloadPrivateAsset = async (event: ReactMouseEvent<HTMLAnchorElement>) => {
    if (repo.anonymousRead) return;
    event.preventDefault();
    if (downloading) return;

    setDownloading(true);
    try {
      const token = getStoredToken();
      const url = new URL(detail.downloadPath, window.location.origin);
      if (!token || url.origin !== window.location.origin) throw new Error('Invalid asset download session or URL');
      if (/^\/api(?:\/|$)/i.test(decodeURIComponent(url.pathname).replace(/\/+/g, '/'))) throw new Error('Invalid protocol download URL');
      // Navigation links cannot send the Console's Bearer session on protocol routes.
      const response = await fetch(url, { headers: { Authorization: `Bearer ${token}` } });
      if (!response.ok) throw new Error(`Asset download returned HTTP ${response.status}`);
      const objectUrl = URL.createObjectURL(await response.blob());
      const link = document.createElement('a');
      link.href = objectUrl;
      link.download = filename;
      document.body.append(link);
      link.click();
      link.remove();
      URL.revokeObjectURL(objectUrl);
    } catch {
      toast.error(t('inspector.downloadFailed'));
    } finally {
      setDownloading(false);
    }
  };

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
                {detail.filename || detail.asset.path}
              </h2>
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

            {detail.artifact && (
              <div className="flex flex-wrap items-center gap-1.5 pt-0.5 text-xs">
                <span
                  className="inline-flex items-center gap-1 rounded border px-2 py-0.5 font-mono text-[11px]"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-primary)' }}
                >
                  {detail.artifact.namespace && (
                    <span style={{ color: 'var(--text-muted)' }}>{detail.artifact.namespace} /</span>
                  )}
                  <span className="font-semibold">{detail.artifact.name}</span>
                  {detail.artifact.version && (
                    <span style={{ color: 'var(--accent-text)' }}>@{detail.artifact.version}</span>
                  )}
                </span>
              </div>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            <CopyButton
              value={`${window.location.origin}${detail.downloadPath}`}
              label={t('search.copyUrl')}
            />
            <a
              href={detail.downloadPath}
              download={filename}
              aria-disabled={downloading || undefined}
              onClick={(event) => void downloadPrivateAsset(event)}
              className="inline-flex h-7 items-center gap-1.5 rounded-md border px-2.5 text-xs font-medium transition-colors hover:bg-[var(--bg-hover)]"
              style={{ borderColor: 'var(--border-strong)', backgroundColor: 'var(--bg-surface)', color: 'var(--text-primary)' }}
            >
              <Download className="h-3.5 w-3.5" />
              {t('common.download')}
            </a>
            {canDelete && (
              <Button size="sm" variant="danger" disabled={deleting} onClick={onDelete}>
                <Trash2 className="h-3.5 w-3.5" />
                {t('common.delete')}
              </Button>
            )}
          </div>
        </div>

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

      <AssetSbomSection assetId={detail.asset.id} filename={detail.filename || detail.asset.path} repo={repo}
        assessmentRepositoryId={assessmentRepositoryId} fallbackLicense={sec.license} />

      <AssetPropertiesSection
        repoId={detail.asset.repoId || repo.id}
        assetId={detail.asset.id}
        canEdit={canDelete}
      />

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
      {siblings.length > 0 && (
        <section className="px-6 py-4" style={{ borderColor: 'var(--border-subtle)' }}>
          <h3 className="mb-2.5 text-[11px] font-semibold uppercase tracking-wider" style={{ color: 'var(--text-muted)' }}>
            {t('inspector.siblingsTitle')} ({siblings.length})
          </h3>
          <div className="flex flex-wrap gap-1.5">
            {siblings.map((sib) => {
              const label = sib.path.split('/').pop() ?? sib.path;
              return (
                <button
                  key={sib.id}
                  type="button"
                  onClick={() => onSelectSibling(sib.path)}
                  className="inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-[11px] transition-colors hover:bg-[var(--bg-hover)]"
                  style={{ borderColor: 'var(--border-subtle)', backgroundColor: 'var(--bg-subtle)', color: 'var(--text-primary)' }}
                >
                  <FileCode2 className="h-3 w-3 opacity-60" />
                  <span>{label}</span>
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
