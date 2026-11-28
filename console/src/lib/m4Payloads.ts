import type {
  AssetSbomDocument,
  CreateStoragePoolRequestWritable,
  CurrentPrincipal,
  GenerateSigningKeyRequest,
  Repository,
  RepositoryFormatConfig,
  RepositoryPublishKey,
  RetentionPolicy,
  RetentionRunResult,
  RetentionSemanticSummary,
  ScannerStatus,
  SecurityPolicy,
  StoragePool,
  StoragePoolConfigView,
  UpdateStoragePoolRequestWritable,
  UpsertSecurityPolicyRequest,
  UpstreamConfigInputWritable,
} from '../client/types.gen';
import { ApiError } from './api';
import {
  buildCreateStoragePoolBody,
  buildUpdateStoragePoolBody,
  type RepoType,
  type S3AuthMode,
  type StoragePoolFormValues,
} from './m1Payloads';
import { isPlatformAdmin } from './m2Payloads';

// ---------------------------------------------------------------------------
// 1. Admin gating for M4 platform features
// ---------------------------------------------------------------------------

/**
 * Independent strict platform-admin gate for Scanner Sidecar status card & query.
 * Delegated `routing:manage` members who are not platform admins MUST return false.
 */
export function canViewScannerStatus(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role'> | null | undefined,
): boolean {
  return isPlatformAdmin(principal);
}

/**
 * Independent strict platform-admin gate for signing key staging & activation.
 */
export function canManageSigningKeys(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role'> | null | undefined,
): boolean {
  return isPlatformAdmin(principal);
}

// ---------------------------------------------------------------------------
// 2. Scanner Sidecar status & backpressure telemetry
// ---------------------------------------------------------------------------

export type ScannerStatusState = 'unconfigured' | 'disconnected' | 'db_not_ready' | 'ready';

export function resolveScannerStatusState(
  status: Pick<ScannerStatus, 'configured' | 'connected' | 'dbReady' | 'ready'> | null | undefined,
): ScannerStatusState {
  if (!status || !status.configured) return 'unconfigured';
  if (!status.connected) return 'disconnected';
  if (!status.dbReady || !status.ready) return 'db_not_ready';
  return 'ready';
}

export function computeUtilizationPct(used: number, total: number): number {
  if (!Number.isFinite(used) || !Number.isFinite(total) || total <= 0) return 0;
  return Math.max(0, Math.min(100, Math.round((used / total) * 100)));
}

export function computeScannerDiskAllocatedBytes(
  status: Pick<ScannerStatus, 'diskUsedBytes' | 'diskReservedBytes'>,
): number {
  return Math.max(0, (status.diskUsedBytes || 0) + (status.diskReservedBytes || 0));
}

// ---------------------------------------------------------------------------
// 3. Signing Key staging & atomic activation
// ---------------------------------------------------------------------------

export type SigningKeyAlgorithm = GenerateSigningKeyRequest['algorithm'];

export type SigningKeyValidationError = 'missing_name' | 'staged_requires_repo' | null;

export function validateGenerateSigningKey(input: {
  name: string;
  repoId: string;
  staged: boolean;
}): SigningKeyValidationError {
  if (!input.name.trim()) return 'missing_name';
  const normalizedRepoId = input.repoId === '__platform__' ? '' : input.repoId.trim();
  if (input.staged && !normalizedRepoId) {
    return 'staged_requires_repo';
  }
  return null;
}

export function buildGenerateSigningKeyBody(input: {
  name: string;
  algorithm: SigningKeyAlgorithm;
  repoId: string;
  staged: boolean;
}): GenerateSigningKeyRequest {
  const normalizedRepoId = input.repoId === '__platform__' ? '' : input.repoId.trim();
  const body: GenerateSigningKeyRequest = {
    name: input.name.trim(),
    algorithm: input.algorithm,
  };
  if (normalizedRepoId) {
    body.repoId = normalizedRepoId;
  }
  if (input.staged && normalizedRepoId) {
    body.staged = true;
  }
  return body;
}

// ---------------------------------------------------------------------------
// 4. Repository Security Policy (Sidecar / Group Reuse / Ignored CVEs) & SBOM
// ---------------------------------------------------------------------------

export type ScannerModeOption = 'builtin' | 'trivy' | 'grype_local' | 'grype_sidecar';
export type BlockSeverityOption = SecurityPolicy['blockSeverity'];

export const IGNORED_VULN_ID_REGEX = /^[A-Z0-9][A-Z0-9._:-]{0,127}$/;
export const MAX_IGNORED_VULN_IDS = 200;

export function resolveScannerModeOption(
  policy: Pick<SecurityPolicy, 'scannerDriver' | 'scannerExecution'> | null | undefined,
): ScannerModeOption {
  if (!policy) return 'builtin';
  if (policy.scannerDriver === 'grype') {
    return policy.scannerExecution === 'sidecar' ? 'grype_sidecar' : 'grype_local';
  }
  if (policy.scannerDriver === 'trivy') return 'trivy';
  return 'builtin';
}

export function normalizeVulnerabilityId(raw: string): string {
  return raw.trim().toUpperCase();
}

export function validateVulnerabilityId(raw: string): 'empty' | 'invalid_format' | null {
  const normalized = normalizeVulnerabilityId(raw);
  if (!normalized) return 'empty';
  if (!IGNORED_VULN_ID_REGEX.test(normalized)) return 'invalid_format';
  return null;
}

export function normalizeIgnoredVulnerabilityIds(ids: readonly string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of ids) {
    const id = normalizeVulnerabilityId(raw);
    if (!id || !IGNORED_VULN_ID_REGEX.test(id) || seen.has(id)) continue;
    seen.add(id);
    out.push(id);
    if (out.length >= MAX_IGNORED_VULN_IDS) break;
  }
  out.sort();
  return out;
}

export interface UpsertSecurityPolicyFormInput {
  repoType: RepoType;
  scannerMode: ScannerModeOption;
  blockSeverity: BlockSeverityOption;
  scanOnPublish: boolean;
  groupScanReuse: boolean;
  quarantineEnabled: boolean;
  blockUnscanned: boolean;
  requireSignature: boolean;
  ignoredVulnerabilityIds: readonly string[];
}

/**
 * Builds PUT /api/v1/repositories/{id}/security/policy body with strict M4 invariants:
 * - Sidecar mode sends `{ scannerDriver: 'grype', scannerExecution: 'sidecar' }`.
 * - Switching back to local Grype explicitly sends `{ scannerDriver: 'grype', scannerExecution: 'local' }`.
 * - Group repos send `groupScanReuse` and OMIT `scanOnPublish`.
 * - Hosted/Proxy repos send `scanOnPublish` and OMIT `groupScanReuse`.
 * - `ignoredVulnerabilityIds` is always sent as a normalized array (including `[]` to clear).
 */
export function buildUpsertSecurityPolicyBody(
  input: UpsertSecurityPolicyFormInput,
): UpsertSecurityPolicyRequest {
  let scannerDriver: 'builtin' | 'trivy' | 'grype';
  let scannerExecution: 'local' | 'sidecar';

  switch (input.scannerMode) {
    case 'grype_sidecar':
      scannerDriver = 'grype';
      scannerExecution = 'sidecar';
      break;
    case 'grype_local':
      scannerDriver = 'grype';
      scannerExecution = 'local';
      break;
    case 'trivy':
      scannerDriver = 'trivy';
      scannerExecution = 'local';
      break;
    case 'builtin':
    default:
      scannerDriver = 'builtin';
      scannerExecution = 'local';
      break;
  }

  const body: UpsertSecurityPolicyRequest = {
    quarantineEnabled: input.quarantineEnabled,
    blockSeverity: input.blockSeverity,
    blockUnscanned: input.blockUnscanned,
    requireSignature: input.requireSignature,
    scannerDriver,
    scannerExecution,
    ignoredVulnerabilityIds: normalizeIgnoredVulnerabilityIds(input.ignoredVulnerabilityIds),
  };

  if (input.repoType === 'group') {
    body.groupScanReuse = input.groupScanReuse;
  } else {
    body.scanOnPublish = input.scanOnPublish;
  }

  return body;
}

export type SbomFormatFilter = 'cyclonedx' | 'spdx';

export function buildAssetSbomQueryKey(
  assetId: string,
  repositoryId: string | undefined,
  format: SbomFormatFilter,
): readonly ['asset', string, 'sbom', string, SbomFormatFilter] {
  return ['asset', assetId, 'sbom', repositoryId ?? '', format] as const;
}

export function resolveAssetSbomRepositoryId(
  repo: Pick<Repository, 'id' | 'type'> | null | undefined,
): string | undefined {
  if (!repo || repo.type !== 'group') return undefined;
  return repo.id;
}

export function isAssetSbomNotFoundError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404;
}

export function pickSbomDocument(
  items: readonly AssetSbomDocument[] | null | undefined,
  format: SbomFormatFilter,
): AssetSbomDocument | null {
  const list = items ?? [];
  return list.find((d) => d.format === format) ?? null;
}

// ---------------------------------------------------------------------------
// 5. Semantic Retention helpers
// ---------------------------------------------------------------------------

export type RetentionVersionGrouping = RetentionPolicy['versionGrouping'];

export function resolveRetentionVersionGrouping(
  policy: Pick<RetentionPolicy, 'versionGrouping'> | null | undefined,
  repoFormat?: string | null,
): RetentionVersionGrouping {
  if (policy?.versionGrouping) return policy.versionGrouping;
  if (repoFormat === 'maven') return 'maven_snapshot_build';
  if (repoFormat === 'oci') return 'oci_manifest_digest';
  return 'asset';
}

export function hasSemanticRetentionSummary(
  result: Pick<RetentionRunResult, 'semantic'> | null | undefined,
): result is { semantic: RetentionSemanticSummary } {
  return Boolean(result?.semantic);
}

// ---------------------------------------------------------------------------
// 6. Proxy Progressive Streaming Download single-field PATCH
// ---------------------------------------------------------------------------

/**
 * Builds a minimal single-field dirty PATCH for toggling `streamingDownloadEnabled`
 * while preserving the existing upstream URL and credentials on the server.
 */
export function buildStreamingDownloadPatch(
  current: boolean,
  next: boolean,
): { upstream: Pick<UpstreamConfigInputWritable, 'streamingDownloadEnabled'> } | null {
  if (current === next) return null;
  return {
    upstream: {
      streamingDownloadEnabled: next,
    },
  };
}

// ---------------------------------------------------------------------------
// 7. Storage Pools M4: Azure Blob + Local FS Reverse-Proxy Offload
// ---------------------------------------------------------------------------

export type StoragePoolDriverM4 = 's3' | 'fs' | 'azure_blob';
export type AzureAuthMode = 'shared_key' | 'sas' | 'default_credential';
export type FsAccelHeader = 'X-Accel-Redirect' | 'X-Sendfile';

export const AZURE_ACCOUNT_NAME_REGEX = /^[a-z0-9]{3,24}$/;
export const AZURE_CONTAINER_NAME_REGEX = /^[a-z0-9](?:[a-z0-9]|-(?=[a-z0-9])){1,61}[a-z0-9]$/;
export const SEGMENT_REGEX = /^[A-Za-z0-9_-][A-Za-z0-9._-]*$/;

export function resolveAzureAuthMode(
  config: Pick<StoragePoolConfigView, 'authMode'> | undefined,
): AzureAuthMode {
  if (config?.authMode === 'sas') return 'sas';
  if (config?.authMode === 'default_credential') return 'default_credential';
  return 'shared_key';
}

export function resolveFsAccelHeader(
  config: Pick<StoragePoolConfigView, 'fsAccelHeader'> | undefined,
): FsAccelHeader {
  return config?.fsAccelHeader === 'X-Sendfile' ? 'X-Sendfile' : 'X-Accel-Redirect';
}

export function resolveFsAccelHeaderChange(
  nextHeader: FsAccelHeader,
  currentPrefix: string,
): { fsAccelHeader: FsAccelHeader; fsAccelPrefix: string } {
  if (nextHeader === 'X-Sendfile') {
    return { fsAccelHeader: 'X-Sendfile', fsAccelPrefix: '' };
  }
  return { fsAccelHeader: 'X-Accel-Redirect', fsAccelPrefix: currentPrefix };
}

export type FsAccelValidationError = 'missing_prefix' | 'invalid_prefix' | null;

export function validateFsAccelConfig(params: {
  fsAccelEnabled: boolean;
  fsAccelHeader: FsAccelHeader;
  fsAccelPrefix: string;
}): FsAccelValidationError {
  if (!params.fsAccelEnabled) return null;
  if (params.fsAccelHeader !== 'X-Accel-Redirect') return null;
  const trimmed = params.fsAccelPrefix.trim();
  if (!trimmed) return 'missing_prefix';
  if (trimmed.length > 512 || !trimmed.startsWith('/')) return 'invalid_prefix';
  const stripped = trimmed.replace(/^\/+/, '').replace(/\/+$/, '');
  if (!stripped) return 'invalid_prefix';
  const segments = stripped.split('/');
  if (segments.some((seg) => !seg || !SEGMENT_REGEX.test(seg))) {
    return 'invalid_prefix';
  }
  return null;
}

export type AzureValidationError =
  | 'invalid_account_name'
  | 'invalid_container'
  | 'invalid_prefix'
  | 'missing_account_key'
  | 'missing_sas_token'
  | null;

export function validateAzureStoragePool(params: {
  isEdit: boolean;
  initialMode: AzureAuthMode;
  hasAccountKey: boolean;
  hasSasToken: boolean;
  accountName: string;
  container: string;
  prefix: string;
  authMode: AzureAuthMode;
  accountKey: string;
  sasToken: string;
}): AzureValidationError {
  const accountName = params.accountName.trim();
  if (!AZURE_ACCOUNT_NAME_REGEX.test(accountName)) {
    return 'invalid_account_name';
  }

  const container = params.container.trim();
  if (!AZURE_CONTAINER_NAME_REGEX.test(container)) {
    return 'invalid_container';
  }

  const prefix = params.prefix.trim();
  if (prefix) {
    if (new TextEncoder().encode(prefix).length > 900 || prefix.startsWith('/')) {
      return 'invalid_prefix';
    }
    const stripped = prefix.endsWith('/') ? prefix.slice(0, -1) : prefix;
    if (!stripped || stripped.endsWith('/')) {
      return 'invalid_prefix';
    }
    const segs = stripped.split('/');
    if (segs.some((s) => !s || !SEGMENT_REGEX.test(s))) {
      return 'invalid_prefix';
    }
  }

  const modeChanged = params.isEdit && params.authMode !== params.initialMode;

  if (params.authMode === 'shared_key') {
    const needsKey = !params.isEdit || modeChanged || !params.hasAccountKey;
    if (needsKey && !params.accountKey.trim()) {
      return 'missing_account_key';
    }
  } else if (params.authMode === 'sas') {
    const needsSas = !params.isEdit || modeChanged || !params.hasSasToken;
    if (needsSas && !params.sasToken.trim()) {
      return 'missing_sas_token';
    }
  }

  return null;
}

export function needsAzureAuthModeSwitchNotice(
  isEdit: boolean,
  initial: Pick<StoragePool, 'driver' | 'config'> | null,
  nextMode: AzureAuthMode,
): boolean {
  if (!isEdit || !initial || initial.driver !== 'azure_blob') return false;
  return resolveAzureAuthMode(initial.config) !== nextMode;
}

export interface StoragePoolFormValuesM4 extends Omit<StoragePoolFormValues, 'driver'> {
  driver: StoragePoolDriverM4;
  // FS reverse-proxy offload
  fsAccelEnabled: boolean;
  fsAccelHeader: FsAccelHeader;
  fsAccelPrefix: string;
  // Azure Blob
  accountName: string;
  container: string;
  azureEndpoint: string;
  azurePrefix: string;
  azureAuthMode: AzureAuthMode;
  accountKey: string;
  sasToken: string;
}

export function buildCreateStoragePoolM4Body(
  values: StoragePoolFormValuesM4,
): CreateStoragePoolRequestWritable {
  if (values.driver === 's3') {
    return buildCreateStoragePoolBody({ ...values, driver: 's3' });
  }

  if (values.driver === 'fs') {
    const body: CreateStoragePoolRequestWritable = {
      name: values.name.trim(),
      driver: 'fs',
      isDefault: values.isDefault,
      rootDir: values.rootDir.trim(),
      fsAccelEnabled: values.fsAccelEnabled,
    };
    if (values.fsAccelEnabled) {
      body.fsAccelHeader = values.fsAccelHeader;
      if (values.fsAccelHeader === 'X-Accel-Redirect') {
        body.fsAccelPrefix = values.fsAccelPrefix.trim();
      }
    }
    return body;
  }

  // azure_blob
  const body: CreateStoragePoolRequestWritable = {
    name: values.name.trim(),
    driver: 'azure_blob',
    isDefault: values.isDefault,
    accountName: values.accountName.trim(),
    container: values.container.trim(),
    authMode: values.azureAuthMode,
  };
  const endpoint = values.azureEndpoint.trim();
  if (endpoint) body.endpoint = endpoint;
  const prefix = values.azurePrefix.trim();
  if (prefix) body.prefix = prefix;

  if (values.azureAuthMode === 'shared_key' && values.accountKey.trim()) {
    body.accountKey = values.accountKey.trim();
  } else if (values.azureAuthMode === 'sas' && values.sasToken.trim()) {
    body.sasToken = values.sasToken.trim();
  }

  return body;
}

export function buildUpdateStoragePoolM4Body(
  initial: Pick<StoragePool, 'driver' | 'config'>,
  values: StoragePoolFormValuesM4,
): UpdateStoragePoolRequestWritable {
  if (values.driver === 's3') {
    return buildUpdateStoragePoolBody(initial, { ...values, driver: 's3' });
  }

  if (values.driver === 'fs') {
    const body: UpdateStoragePoolRequestWritable = {
      name: values.name.trim(),
      isDefault: values.isDefault,
      rootDir: values.rootDir.trim(),
      fsAccelEnabled: values.fsAccelEnabled,
    };
    if (values.fsAccelEnabled) {
      body.fsAccelHeader = values.fsAccelHeader;
      body.fsAccelPrefix =
        values.fsAccelHeader === 'X-Sendfile' ? '' : values.fsAccelPrefix.trim();
    } else if (initial.config.fsAccelPrefix) {
      body.fsAccelPrefix = '';
    }
    return body;
  }

  // azure_blob
  const initialMode = resolveAzureAuthMode(initial.config);
  const modeChanged = values.azureAuthMode !== initialMode;
  const body: UpdateStoragePoolRequestWritable = {
    name: values.name.trim(),
    isDefault: values.isDefault,
    accountName: values.accountName.trim(),
    container: values.container.trim(),
    endpoint: values.azureEndpoint.trim(),
    prefix: values.azurePrefix.trim(),
  };

  if (modeChanged) {
    body.authMode = values.azureAuthMode;
  }

  if (values.azureAuthMode === 'shared_key' && values.accountKey.trim()) {
    body.accountKey = values.accountKey.trim();
  } else if (values.azureAuthMode === 'sas' && values.sasToken.trim()) {
    body.sasToken = values.sasToken.trim();
  }

  return body;
}

// ---------------------------------------------------------------------------
// 8. RPM / APT / OHPM Repository Format Advanced Config (`formatConfig`)
// ---------------------------------------------------------------------------

export const RPM_REPODATA_DEPTH_MIN = 0;
export const RPM_REPODATA_DEPTH_MAX = 5;

export const APT_REFRESH_MIN_SECONDS = 60;
export const APT_REFRESH_MAX_SECONDS = 604800; // 7 days
export const APT_VALIDITY_MAX_SECONDS = 2592000; // 30 days

export const APT_REFRESH_PRESETS = [
  { key: 'off', seconds: 0 },
  { key: '12h', seconds: 43200 },
  { key: '24h', seconds: 86400 },
] as const;

export const OHPM_PUBLISH_ID_REGEX = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$/;
export const MAX_OHPM_PUBLISH_KEYS = 64;
export const MAX_OHPM_PUBLIC_KEY_BYTES = 8192;

export function isM4AdvancedConfigFormat(format: string | null | undefined): format is 'rpm' | 'apt' | 'ohpm' {
  return format === 'rpm' || format === 'apt' || format === 'ohpm';
}

export function validateRpmFormatConfig(repodataDepth: number): 'invalid_depth' | null {
  if (!Number.isInteger(repodataDepth) || repodataDepth < RPM_REPODATA_DEPTH_MIN || repodataDepth > RPM_REPODATA_DEPTH_MAX) {
    return 'invalid_depth';
  }
  return null;
}

export function buildRpmFormatConfig(repodataDepth: number): RepositoryFormatConfig {
  const clamped = Math.max(RPM_REPODATA_DEPTH_MIN, Math.min(RPM_REPODATA_DEPTH_MAX, Math.trunc(repodataDepth || 0)));
  return {
    repodataDepth: clamped,
  };
}

export function computeAptAutoValiditySeconds(refreshSeconds: number): number {
  if (!Number.isFinite(refreshSeconds) || refreshSeconds <= 0) return 0;
  return Math.max(86400, 3 * Math.trunc(refreshSeconds));
}

export type AptFormatConfigError =
  | 'refresh_out_of_range'
  | 'validity_requires_refresh'
  | 'validity_must_exceed_refresh'
  | 'validity_out_of_range'
  | null;

export function validateAptFormatConfig(params: {
  aptSignatureRefreshSeconds: number;
  aptSignatureValiditySeconds: number;
}): AptFormatConfigError {
  const refresh = params.aptSignatureRefreshSeconds;
  const validity = params.aptSignatureValiditySeconds;

  if (!Number.isInteger(refresh) || refresh < 0) return 'refresh_out_of_range';
  if (refresh > 0 && (refresh < APT_REFRESH_MIN_SECONDS || refresh > APT_REFRESH_MAX_SECONDS)) {
    return 'refresh_out_of_range';
  }

  if (!Number.isInteger(validity) || validity < 0) return 'validity_out_of_range';
  if (validity === 0) return null;

  if (refresh === 0) return 'validity_requires_refresh';
  if (validity <= refresh) return 'validity_must_exceed_refresh';
  if (validity > APT_VALIDITY_MAX_SECONDS) return 'validity_out_of_range';
  return null;
}

export function buildAptFormatConfig(params: {
  aptSignatureRefreshSeconds: number;
  aptSignatureValiditySeconds: number;
}): RepositoryFormatConfig {
  const refresh = Math.max(0, Math.trunc(params.aptSignatureRefreshSeconds || 0));
  const validity = refresh === 0 ? 0 : Math.max(0, Math.trunc(params.aptSignatureValiditySeconds || 0));
  return {
    aptSignatureRefreshSeconds: refresh,
    aptSignatureValiditySeconds: validity,
  };
}

export type OhpmPublishKeysError =
  | 'too_many_keys'
  | 'invalid_publish_id'
  | 'duplicate_publish_id'
  | 'missing_user_id'
  | 'missing_public_key'
  | 'public_key_too_large'
  | null;

export function validateOhpmPublishKeys(keys: readonly RepositoryPublishKey[]): OhpmPublishKeysError {
  if (keys.length > MAX_OHPM_PUBLISH_KEYS) return 'too_many_keys';
  const seen = new Set<string>();
  for (const item of keys) {
    const publishId = item.publishId.trim();
    if (!OHPM_PUBLISH_ID_REGEX.test(publishId)) return 'invalid_publish_id';
    if (seen.has(publishId)) return 'duplicate_publish_id';
    seen.add(publishId);
    if (!item.userId.trim()) return 'missing_user_id';
    const pubKey = item.publicKey.trim();
    if (!pubKey) return 'missing_public_key';
    if (new TextEncoder().encode(pubKey).length > MAX_OHPM_PUBLIC_KEY_BYTES) {
      return 'public_key_too_large';
    }
  }
  return null;
}

export function buildOhpmFormatConfig(keys: readonly RepositoryPublishKey[]): RepositoryFormatConfig {
  return {
    ohpmPublishKeys: keys.map((k) => ({
      publishId: k.publishId.trim(),
      userId: k.userId.trim(),
      publicKey: k.publicKey.trim(),
    })),
  };
}

export type { S3AuthMode };
