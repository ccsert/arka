import type {
  CurrentPrincipal,
  DeleteDirectoryRequest,
  DirectoryDeletePreviewResponse,
  FormatDescriptor,
  MigrationJob,
  MigrationReconciliationItem,
  MigrationSyncRequest,
  Nexus3CompatRoute,
  Repository,
  RetryFailedMigrationRequest,
  StartMigrationJobRequest,
} from '../client/types.gen';
import { hasRepoAction, isPlatformAdmin } from './m2Payloads';

export type MigrationKind = MigrationReconciliationItem['kind'];
export type ReconciliationStatus = MigrationReconciliationItem['status'];
export type MigrationJobStatus = MigrationJob['status'];

export const MIGRATION_KINDS: readonly MigrationKind[] = [
  'asset',
  'user',
  'role',
  'privilege',
  'content_selector',
  'routing_rule',
  'repository_config',
] as const;

export const RECONCILIATION_STATUSES: readonly ReconciliationStatus[] = [
  'succeeded',
  'failed',
  'manual_required',
  'blocked',
  'skipped',
] as const;

export const MAX_RETRY_ITEM_IDS = 200;

/**
 * Only Nexus 3 migration sources support cutover reconciliation mode.
 */
export function supportsMigrationCutover(driver: string | null | undefined): boolean {
  return driver === 'nexus3';
}

/**
 * Resolves mutually exclusive `cutover` and `dryRun` toggles for starting a migration job.
 * - Non-Nexus sources never allow `cutover: true`.
 * - Turning `cutover` ON automatically disables and clears `dryRun`.
 * - While `cutover` is ON, `dryRun` cannot be turned ON.
 */
export function resolveCutoverDryRunState(
  current: { cutover: boolean; dryRun: boolean },
  change: { cutover?: boolean; dryRun?: boolean },
  supportsCutover: boolean,
): { cutover: boolean; dryRun: boolean } {
  if (!supportsCutover) {
    return {
      cutover: false,
      dryRun: change.dryRun ?? current.dryRun,
    };
  }
  const nextCutover = change.cutover ?? current.cutover;
  if (nextCutover) {
    return {
      cutover: true,
      dryRun: false,
    };
  }
  return {
    cutover: false,
    dryRun: change.dryRun ?? current.dryRun,
  };
}

/**
 * Builds POST /api/v1/migrations/jobs payload enforcing strict `cutover` vs `dryRun` mutual exclusion.
 */
export function buildStartMigrationJobBody(input: {
  sourceId: string;
  sourceDriver: string | null | undefined;
  sourceRepoName: string;
  targetRepoId: string;
  cutover: boolean;
  dryRun: boolean;
}): StartMigrationJobRequest {
  const canCutover = supportsMigrationCutover(input.sourceDriver);
  const useCutover = canCutover && Boolean(input.cutover);

  const body: StartMigrationJobRequest = {
    sourceId: input.sourceId.trim(),
    sourceRepoName: input.sourceRepoName.trim(),
    targetRepoId: input.targetRepoId.trim(),
    dryRun: useCutover ? false : Boolean(input.dryRun),
  };

  if (useCutover) {
    body.cutover = true;
  }

  return body;
}

/**
 * Returns true when a migration job has reached a terminal state and polling should stop.
 */
export function isMigrationJobTerminal(status: MigrationJobStatus | string | null | undefined): boolean {
  return status === 'completed' || status === 'failed' || status === 'canceled';
}

/**
 * Deduplicates and trims selected failed item IDs.
 */
export function normalizeSelectedItemIds(itemIds: readonly string[]): string[] {
  const seen = new Set<string>();
  const result: string[] = [];
  for (const raw of itemIds) {
    const id = raw.trim();
    if (!id || seen.has(id)) continue;
    seen.add(id);
    result.push(id);
    if (result.length >= MAX_RETRY_ITEM_IDS) break;
  }
  return result;
}

/**
 * Selected-item retry requires at least 1 selected failed asset ID to cleanly distinguish
 * from bulk retry of all failed assets.
 */
export function canRetrySelectedFailedItems(itemIds: readonly string[]): boolean {
  return normalizeSelectedItemIds(itemIds).length > 0;
}

/**
 * Builds POST /api/v1/migrations/jobs/{id}/retry-failed payload for selected failed assets.
 * Returns null if no valid item IDs are selected.
 */
export function buildRetrySelectedFailedBody(
  sourceRepository: string,
  selectedIds: readonly string[],
): RetryFailedMigrationRequest | null {
  const ids = normalizeSelectedItemIds(selectedIds);
  if (ids.length === 0) return null;
  return {
    kind: 'asset',
    repository: sourceRepository.trim(),
    itemIds: ids,
  };
}

/**
 * Builds POST /api/v1/migrations/jobs/{id}/retry-failed payload for retrying all failed assets
 * in the repository (omits `itemIds` explicitly).
 */
export function buildRetryAllFailedAssetsBody(sourceRepository: string): RetryFailedMigrationRequest {
  return {
    kind: 'asset',
    repository: sourceRepository.trim(),
  };
}

/**
 * Builds POST /api/v1/migrations/jobs/{id}/sync payload.
 * Preserves the exact saved watermark string of the current job; sends `{}` when empty/null.
 * Never fabricates a client-side timestamp.
 */
export function buildSyncCutoverBody(jobWatermark: string | null | undefined): MigrationSyncRequest {
  const trimmed = jobWatermark?.trim() ?? '';
  if (!trimmed) {
    return {};
  }
  return { since: trimmed };
}

/**
 * Formats the arkactl CLI cutover readiness gate command for one-click copy.
 */
export function buildCutoverCheckCliCommand(jobId: string, sourceWide: boolean): string {
  const id = jobId.trim();
  return sourceWide
    ? `arkactl migration cutover-check ${id} --source-wide --json`
    : `arkactl migration cutover-check ${id} --json`;
}

/**
 * Finds the matching format descriptor by `FormatDescriptor.name === format`.
 */
export function findFormatDescriptor(
  formats: readonly FormatDescriptor[] | null | undefined,
  format: string | null | undefined,
): FormatDescriptor | undefined {
  if (!formats || !format) return undefined;
  return formats.find((f) => f.name === format);
}

/**
 * Four-condition fail-closed gate for rendering the hosted directory delete menu entry:
 * 1. Private console (`!publicMode`)
 * 2. Hosted repository (`repo.type === 'hosted'`)
 * 3. Format capability explicitly supports hosted directory delete (`capabilities.hostedDirectoryDelete === true`)
 * 4. Caller has repository write permission (`hasRepoAction(repo, 'write')`)
 *
 * Returns false if formats are not yet loaded or any condition is unmet.
 */
export function canShowDirectoryDeleteEntry(params: {
  publicMode: boolean;
  repo: Pick<Repository, 'type' | 'format' | 'allowedActions'> | null | undefined;
  formats: readonly FormatDescriptor[] | null | undefined;
}): boolean {
  if (params.publicMode) return false;
  if (!params.repo || params.repo.type !== 'hosted') return false;
  const descriptor = findFormatDescriptor(params.formats, params.repo.format);
  if (descriptor?.capabilities?.hostedDirectoryDelete !== true) return false;
  return hasRepoAction(params.repo, 'write');
}

/**
 * Returns true if the server preview indicates deletion is blocked by policy or CSEL/grants.
 */
export function isDirectoryDeletePreviewBlocked(
  preview: Pick<DirectoryDeletePreviewResponse, 'allowed' | 'deniedCount'> | null | undefined,
): boolean {
  if (!preview) return true;
  return preview.allowed !== true || preview.deniedCount > 0;
}

/**
 * Returns true only when the preview permits deletion (allowed && deniedCount === 0)
 * AND the user typed an exact character-for-character match for `preview.prefix`.
 */
export function canConfirmDirectoryDelete(
  preview: Pick<DirectoryDeletePreviewResponse, 'allowed' | 'deniedCount' | 'prefix'> | null | undefined,
  confirmPrefix: string,
): boolean {
  if (!preview || isDirectoryDeletePreviewBlocked(preview)) return false;
  if (!preview.prefix) return false;
  return confirmPrefix === preview.prefix;
}

/**
 * Builds POST /api/v1/repositories/{id}/directories/delete payload ensuring `prefix === confirmPrefix`.
 * Returns null if confirmation does not strictly match.
 */
export function buildDeleteDirectoryBody(
  preview: Pick<DirectoryDeletePreviewResponse, 'allowed' | 'deniedCount' | 'prefix' | 'fingerprint' | 'recoveryDays'> | null | undefined,
  confirmPrefix: string,
): DeleteDirectoryRequest | null {
  if (!canConfirmDirectoryDelete(preview, confirmPrefix) || !preview) {
    return null;
  }
  return {
    prefix: preview.prefix,
    confirmPrefix,
    ...(preview.fingerprint ? { expectedFingerprint: preview.fingerprint } : {}),
    ...(preview.recoveryDays ? { recoveryDays: preview.recoveryDays } : {}),
  };
}

/**
 * Returns true if `assetPath` belongs to the deleted directory subtree `deletedPrefix`.
 * Normalizes leading/trailing slashes and prevents sibling prefix false positives
 * (e.g. `com/acme/app` does NOT match `com/acme/app2/file.jar`).
 */
export function isPathWithinDirectoryPrefix(assetPath: string, deletedPrefix: string): boolean {
  const normAsset = assetPath.replace(/^\/+/, '');
  const normPrefix = deletedPrefix.replace(/^\/+/, '').replace(/\/+$/, '');
  if (!normAsset || !normPrefix) return false;
  return normAsset === normPrefix || normAsset.startsWith(`${normPrefix}/`);
}

/**
 * Independent strict admin gate for Nexus 3 REST compatibility status card & query.
 * Delegated `routing:manage` members who are not platform admins MUST return false.
 */
export function canViewNexus3Compat(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role'> | null | undefined,
): boolean {
  return isPlatformAdmin(principal);
}

/**
 * Stable unique row key for Nexus 3 compatibility routes combining HTTP method and full path template.
 */
export function getNexus3CompatRouteKey(route: Pick<Nexus3CompatRoute, 'method' | 'path'>): string {
  return `${route.method}:${route.path}`;
}
