import type {
  CreateStoragePoolRequest,
  OidcProvider,
  StoragePool,
  StoragePoolConfigView,
  UpdateStoragePoolRequest,
  UpstreamConfigInputWritable,
  UpstreamConfigView,
  UpsertOidcProviderRequest,
} from '../client/types.gen';

export type WritePolicy = 'allow' | 'allow_once' | 'deny';
export type RepoType = 'hosted' | 'proxy' | 'group';
export type S3AuthMode = 'static' | 'aws_default';

/**
 * CreateRepository writePolicy rule:
 * - Only hosted repositories carry writePolicy; proxy/group omit it.
 * - Default 'allow' is omitted on creation (server defaults to 'allow').
 */
export function buildCreateRepositoryWritePolicy(
  type: RepoType,
  policy: WritePolicy,
): WritePolicy | undefined {
  if (type !== 'hosted') return undefined;
  return policy === 'allow' ? undefined : policy;
}

/**
 * UpdateRepository writePolicy rule:
 * - Only hosted repositories carry writePolicy.
 * - Omitted when unchanged.
 * - Explicitly sends 'allow' when resetting back to allow.
 */
export function buildUpdateRepositoryWritePolicy(
  type: RepoType,
  currentPolicy: WritePolicy,
  nextPolicy: WritePolicy,
): WritePolicy | undefined {
  if (type !== 'hosted') return undefined;
  if (nextPolicy === currentPolicy) return undefined;
  return nextPolicy;
}

export type WritePolicyChangeRisk = 'block_writes' | 'relax_immutable' | null;

/**
 * Determines whether changing a hosted repository's writePolicy requires
 * an explicit risk confirmation dialog.
 */
export function getWritePolicyChangeRisk(
  currentPolicy: WritePolicy,
  nextPolicy: WritePolicy,
): WritePolicyChangeRisk {
  if (currentPolicy === nextPolicy) return null;
  if (nextPolicy === 'deny') return 'block_writes';
  if (currentPolicy === 'allow_once' && nextPolicy === 'allow') return 'relax_immutable';
  return null;
}

/**
 * Legacy S3 pools without an explicit authMode echo 'static'.
 */
export function resolvePoolAuthMode(config: Pick<StoragePoolConfigView, 'authMode'> | undefined): S3AuthMode {
  return config?.authMode === 'aws_default' ? 'aws_default' : 'static';
}

export interface StoragePoolFormValues {
  name: string;
  driver: 's3' | 'fs';
  isDefault: boolean;
  rootDir: string;
  endpoint: string;
  publicEndpoint: string;
  region: string;
  bucket: string;
  authMode: S3AuthMode;
  accessKey: string;
  secretKey: string;
  pathStyle: boolean;
  autoCreateBucket: boolean;
}

export function validateS3PoolCredentials(params: {
  isEdit: boolean;
  initialMode: S3AuthMode;
  authMode: S3AuthMode;
  accessKey: string;
  secretKey: string;
}): 'missing_static_credentials' | null {
  if (params.authMode === 'aws_default') {
    return null;
  }
  const requiresPair = !params.isEdit || params.initialMode === 'aws_default';
  if (requiresPair) {
    if (!params.accessKey.trim() || !params.secretKey) {
      return 'missing_static_credentials';
    }
  }
  return null;
}

export function needsSwitchToAwsDefaultConfirm(
  isEdit: boolean,
  initial: Pick<StoragePool, 'driver' | 'config'> | null,
  nextMode: S3AuthMode,
): boolean {
  if (!isEdit || !initial || initial.driver !== 's3') return false;
  return resolvePoolAuthMode(initial.config) === 'static' && nextMode === 'aws_default';
}

export function buildCreateStoragePoolBody(values: StoragePoolFormValues): CreateStoragePoolRequest {
  if (values.driver === 'fs') {
    return {
      name: values.name.trim(),
      driver: 'fs',
      isDefault: values.isDefault,
      rootDir: values.rootDir.trim(),
    };
  }

  const base: CreateStoragePoolRequest = {
    name: values.name.trim(),
    driver: 's3',
    isDefault: values.isDefault,
    authMode: values.authMode,
    endpoint: values.endpoint.trim(),
    publicEndpoint: values.publicEndpoint.trim() || undefined,
    region: values.region.trim() || undefined,
    bucket: values.bucket.trim(),
    pathStyle: values.pathStyle,
    autoCreateBucket: values.autoCreateBucket,
  };

  if (values.authMode === 'static') {
    const ak = values.accessKey.trim();
    if (ak) base.accessKey = ak;
    if (values.secretKey) base.secretKey = values.secretKey;
  }

  return base;
}

export function buildUpdateStoragePoolBody(
  initial: Pick<StoragePool, 'driver' | 'config'>,
  values: StoragePoolFormValues,
): UpdateStoragePoolRequest {
  if (values.driver === 'fs') {
    return {
      name: values.name.trim(),
      isDefault: values.isDefault,
      rootDir: values.rootDir.trim(),
    };
  }

  const initialMode = resolvePoolAuthMode(initial.config);
  const authModeChanged = values.authMode !== initialMode;

  const body: UpdateStoragePoolRequest = {
    name: values.name.trim(),
    isDefault: values.isDefault,
    endpoint: values.endpoint.trim(),
    publicEndpoint: values.publicEndpoint.trim(),
    region: values.region.trim(),
    bucket: values.bucket.trim(),
    pathStyle: values.pathStyle,
    autoCreateBucket: values.autoCreateBucket,
  };

  if (authModeChanged) {
    body.authMode = values.authMode;
  }

  // Never send accessKey/secretKey when authMode is aws_default, and never send empty strings.
  if (values.authMode === 'static') {
    const ak = values.accessKey.trim();
    if (ak) body.accessKey = ak;
    if (values.secretKey) body.secretKey = values.secretKey;
  }

  return body;
}

/**
 * Checks whether upserting an OIDC provider by name will clear an already-stored Client Secret.
 * Backend `upsertOIDCProvider` clears existing secret when `clientSecret` is omitted or empty.
 */
export function findExistingOidcWithSecret(
  editing: Pick<OidcProvider, 'id' | 'name' | 'hasClientSecret'> | null,
  name: string,
  providers: readonly Pick<OidcProvider, 'id' | 'name' | 'hasClientSecret'>[],
): Pick<OidcProvider, 'id' | 'name' | 'hasClientSecret'> | null {
  const trimmed = name.trim();
  if (editing && editing.hasClientSecret && (!trimmed || editing.name === trimmed)) {
    return editing;
  }
  if (!trimmed) return null;
  const match = providers.find((p) => p.name === trimmed && p.hasClientSecret);
  return match ?? null;
}

export function willClearOidcSecretOnSave(
  editing: Pick<OidcProvider, 'id' | 'name' | 'hasClientSecret'> | null,
  name: string,
  providers: readonly Pick<OidcProvider, 'id' | 'name' | 'hasClientSecret'>[],
  clientSecret: string,
): boolean {
  if (clientSecret.length > 0) return false;
  return findExistingOidcWithSecret(editing, name, providers) !== null;
}

export function buildUpsertOidcBody(values: {
  name: string;
  issuerUrl: string;
  clientId: string;
  clientSecret: string;
  redirectUrl: string;
  defaultRole: 'member' | 'admin';
  enabled: boolean;
  adminGroups?: string[];
  scopes?: string[];
}): UpsertOidcProviderRequest {
  const body: UpsertOidcProviderRequest = {
    name: values.name.trim(),
    issuerUrl: values.issuerUrl.trim(),
    clientId: values.clientId.trim(),
    redirectUrl: values.redirectUrl.trim(),
    defaultRole: values.defaultRole,
    enabled: values.enabled,
  };
  if (values.clientSecret.length > 0) {
    body.clientSecret = values.clientSecret;
  }
  if (values.adminGroups && values.adminGroups.length > 0) {
    body.adminGroups = values.adminGroups;
  }
  if (values.scopes && values.scopes.length > 0) {
    body.scopes = values.scopes;
  }
  return body;
}

export interface UpstreamFormValues {
  url: string;
  username: string;
  password: string;
  bearerToken: string;
  proxyUrl: string;
  proxyUsername: string;
  proxyPassword: string;
  clearProxyAuth: boolean;
  cacheTtlSeconds: number;
  metadataCacheTtlSeconds: number;
  negativeCacheTtlSeconds: number;
  pullThroughPersist: boolean;
}

/**
 * Builds PATCH payload for repository upstream + outbound proxy settings.
 * - Blank origin password / bearerToken / proxyPassword are omitted to keep stored values.
 * - clearProxyAuth: true omits proxyUsername/proxyPassword so they don't conflict.
 * - Never submits boolean flags as password strings.
 */
export function buildUpdateUpstreamPayload(
  initial: Pick<UpstreamConfigView, 'proxyUrl'> | undefined,
  values: UpstreamFormValues,
): UpstreamConfigInputWritable {
  const trimmedProxyUrl = values.proxyUrl.trim();
  const payload: UpstreamConfigInputWritable = {
    url: values.url.trim(),
    cacheTtlSeconds: values.cacheTtlSeconds,
    metadataCacheTtlSeconds: values.metadataCacheTtlSeconds,
    negativeCacheTtlSeconds: values.negativeCacheTtlSeconds,
    pullThroughPersist: values.pullThroughPersist,
  };

  if (values.username.trim()) {
    payload.username = values.username.trim();
  }
  if (values.password.length > 0) {
    payload.password = values.password;
  }
  if (values.bearerToken.length > 0) {
    payload.bearerToken = values.bearerToken;
  }

  // Explicitly send proxyUrl: "" only when disabling an existing proxy, or non-empty URL.
  if (trimmedProxyUrl.length > 0) {
    payload.proxyUrl = trimmedProxyUrl;
  } else if (initial?.proxyUrl) {
    payload.proxyUrl = '';
  }

  if (values.clearProxyAuth) {
    payload.clearProxyAuth = true;
  } else {
    if (values.proxyUsername.trim()) {
      payload.proxyUsername = values.proxyUsername.trim();
    }
    if (values.proxyPassword.length > 0) {
      payload.proxyPassword = values.proxyPassword;
    }
  }

  return payload;
}
