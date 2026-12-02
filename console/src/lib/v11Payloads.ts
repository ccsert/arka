import type {
  CreateMigrationSourceRequestWritable,
  CreateStoragePoolRequestWritable,
  CreateWorkloadOidcProviderRequestWritable,
  PromoteBuildRequestWritable,
  PropertyEntry,
  StoragePool,
  StoragePoolConfigView,
  UpdateStoragePoolRequestWritable,
  UpdateWorkloadOidcProviderRequestWritable,
} from '../client/types.gen';

// ---------------------------------------------------------------------------
// 1. Property key/value validation & key=value filter parsing
// ---------------------------------------------------------------------------

export const PROPERTY_KEY_REGEX = /^[A-Za-z0-9._-]{1,128}$/;
export const MAX_PROPERTY_VALUE_LEN = 1024;
export const MAX_PROPERTIES_PER_ASSET = 64;

export function isValidPropertyKey(key: string): boolean {
  return PROPERTY_KEY_REGEX.test(key.trim());
}

export function parsePropertyFilter(raw: string): PropertyEntry | null {
  const trimmed = raw.trim();
  const eq = trimmed.indexOf('=');
  if (eq <= 0) return null;
  const key = trimmed.slice(0, eq).trim();
  const value = trimmed.slice(eq + 1);
  if (!PROPERTY_KEY_REGEX.test(key) || value.length > MAX_PROPERTY_VALUE_LEN) {
    return null;
  }
  return { key, value };
}

export function formatPropertyFilter(entry: PropertyEntry): string {
  return `${entry.key}=${entry.value}`;
}

// ---------------------------------------------------------------------------
// 2. Migration Source Driver union & placeholders
// ---------------------------------------------------------------------------

export type MigrationDriverValue = NonNullable<CreateMigrationSourceRequestWritable['driver']>;

export function isMigrationDriverValue(v: string): v is MigrationDriverValue {
  return v === 'nexus3' || v === 'arka' || v === 'artifactory' || v === 'harbor';
}

export function migrationDriverPlaceholder(driver: MigrationDriverValue): string {
  switch (driver) {
    case 'artifactory':
      return 'https://artifactory.internal/artifactory';
    case 'harbor':
      return 'https://harbor.internal';
    case 'arka':
      return 'https://arka-primary.internal';
    case 'nexus3':
    default:
      return 'https://nexus.internal:8081';
  }
}

// ---------------------------------------------------------------------------
// 3. GCS Storage Pool validation & payload builders
// ---------------------------------------------------------------------------

export type GcsAuthMode = 'adc' | 'service_account_json' | 'anonymous';

export const GCS_BUCKET_REGEX = /^[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$/;

export function resolveGcsAuthMode(
  config: Pick<StoragePoolConfigView, 'authMode'> | null | undefined,
): GcsAuthMode {
  if (config?.authMode === 'service_account_json') return 'service_account_json';
  if (config?.authMode === 'anonymous') return 'anonymous';
  return 'adc';
}

export interface GcsPoolFormValues {
  name: string;
  isDefault: boolean;
  bucket: string;
  prefix: string;
  endpoint: string;
  publicEndpoint: string;
  authMode: GcsAuthMode;
  serviceAccountJson: string;
}

export type GcsValidationError = 'invalid_bucket' | 'missing_sa_json' | null;

export function validateGcsPoolForm(input: {
  isEdit: boolean;
  initialMode: GcsAuthMode;
  hasServiceAccountJson: boolean;
  bucket: string;
  authMode: GcsAuthMode;
  serviceAccountJson: string;
}): GcsValidationError {
  const bucket = input.bucket.trim();
  if (!bucket || !GCS_BUCKET_REGEX.test(bucket) || bucket.includes('..')) {
    return 'invalid_bucket';
  }
  const switchingToSa = input.isEdit && input.initialMode !== 'service_account_json';
  if (
    input.authMode === 'service_account_json' &&
    !input.serviceAccountJson.trim() &&
    (!input.isEdit || switchingToSa || !input.hasServiceAccountJson)
  ) {
    return 'missing_sa_json';
  }
  return null;
}

export function buildCreateGcsPoolBody(values: GcsPoolFormValues): CreateStoragePoolRequestWritable {
  const body: CreateStoragePoolRequestWritable = {
    name: values.name.trim(),
    driver: 'gcs',
    isDefault: values.isDefault,
    bucket: values.bucket.trim(),
    authMode: values.authMode,
  };
  const prefix = values.prefix.trim();
  if (prefix) body.prefix = prefix;
  const endpoint = values.endpoint.trim();
  if (endpoint) body.endpoint = endpoint;
  const publicEndpoint = values.publicEndpoint.trim();
  if (publicEndpoint) body.publicEndpoint = publicEndpoint;
  if (values.authMode === 'service_account_json' && values.serviceAccountJson.trim()) {
    body.serviceAccountJson = values.serviceAccountJson.trim();
  }
  return body;
}

export function buildUpdateGcsPoolBody(
  initial: Pick<StoragePool, 'config'>,
  values: GcsPoolFormValues,
): UpdateStoragePoolRequestWritable {
  const initialMode = resolveGcsAuthMode(initial.config);
  const body: UpdateStoragePoolRequestWritable = {
    name: values.name.trim(),
    isDefault: values.isDefault,
    bucket: values.bucket.trim(),
    prefix: values.prefix.trim(),
    endpoint: values.endpoint.trim(),
    publicEndpoint: values.publicEndpoint.trim(),
  };
  if (values.authMode !== initialMode) {
    body.authMode = values.authMode;
  }
  if (values.authMode === 'service_account_json' && values.serviceAccountJson.trim()) {
    body.serviceAccountJson = values.serviceAccountJson.trim();
  }
  return body;
}

// ---------------------------------------------------------------------------
// 4. Workload OIDC presets, constraint validation & snippets
// ---------------------------------------------------------------------------

export interface ClaimRow {
  key: string;
  value: string;
}

export interface WorkloadOidcPreset {
  id: 'github' | 'gitlab' | 'k8s';
  name: string;
  issuerUrl: string;
  audience: string;
  subjectPattern: string;
  claims: ClaimRow[];
}

export const WORKLOAD_OIDC_PRESETS: readonly WorkloadOidcPreset[] = [
  {
    id: 'github',
    name: 'github-actions-main',
    issuerUrl: 'https://token.actions.githubusercontent.com',
    audience: 'arka',
    subjectPattern: 'repo:org/repo:ref:refs/heads/main',
    claims: [
      { key: 'repository', value: 'org/repo' },
      { key: 'ref', value: 'refs/heads/main' },
    ],
  },
  {
    id: 'gitlab',
    name: 'gitlab-ci-prod',
    issuerUrl: 'https://gitlab.com',
    audience: 'arka',
    subjectPattern: 'project_path:group/project:ref_type:branch:ref:main',
    claims: [
      { key: 'project_path', value: 'group/project' },
      { key: 'ref_protected', value: 'true' },
    ],
  },
  {
    id: 'k8s',
    name: 'k8s-release-sa',
    issuerUrl: 'https://kubernetes.default.svc.cluster.local',
    audience: 'arka',
    subjectPattern: 'system:serviceaccount:ci:arka-publisher',
    claims: [],
  },
] as const;

const ENVELOPE_CLAIM_KEYS = new Set(['iss', 'aud', 'exp', 'nbf', 'iat', 'jti']);

function isEnvelopeClaimKey(rawKey: string): boolean {
  const k = rawKey.trim().replace(/^\/+/, '').toLowerCase();
  return ENVELOPE_CLAIM_KEYS.has(k);
}

function hasConcreteWildcardPattern(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  return trimmed.replace(/[*?\s]/g, '').length > 0;
}

export function hasConcreteWorkloadIdentityConstraint(
  subjectPattern: string,
  claims: readonly ClaimRow[],
): boolean {
  if (hasConcreteWildcardPattern(subjectPattern)) return true;
  return claims.some(
    (c) =>
      c.key.trim().length > 0 &&
      !isEnvelopeClaimKey(c.key) &&
      hasConcreteWildcardPattern(c.value),
  );
}

export function buildClaimMatchesMap(claims: readonly ClaimRow[]): Record<string, string> {
  const out: Record<string, string> = {};
  for (const row of claims) {
    const key = row.key.trim();
    const val = row.value.trim();
    if (key && val) {
      out[key] = val;
    }
  }
  return out;
}

export function buildCreateWorkloadOidcBody(input: {
  name: string;
  issuerUrl: string;
  audience: string;
  jwksUrl: string;
  subjectPattern: string;
  claims: readonly ClaimRow[];
  principalUserId: string;
  scopes: Array<'read' | 'write'>;
  maxTtlSeconds: number;
  enabled: boolean;
}): CreateWorkloadOidcProviderRequestWritable {
  const body: CreateWorkloadOidcProviderRequestWritable = {
    name: input.name.trim(),
    issuerUrl: input.issuerUrl.trim(),
    audience: input.audience.trim(),
    principalUserId: input.principalUserId,
    scopes: input.scopes,
    maxTtlSeconds: Math.max(60, Math.min(3600, Math.trunc(input.maxTtlSeconds || 900))),
    enabled: input.enabled,
  };
  if (input.jwksUrl.trim()) body.jwksUrl = input.jwksUrl.trim();
  if (input.subjectPattern.trim()) body.subjectPattern = input.subjectPattern.trim();
  const claimMatches = buildClaimMatchesMap(input.claims);
  if (Object.keys(claimMatches).length > 0) body.claimMatches = claimMatches;
  return body;
}

export function buildUpdateWorkloadOidcBody(input: {
  name: string;
  issuerUrl: string;
  audience: string;
  jwksUrl: string;
  subjectPattern: string;
  claims: readonly ClaimRow[];
  principalUserId: string;
  scopes: Array<'read' | 'write'>;
  maxTtlSeconds: number;
  enabled: boolean;
}): UpdateWorkloadOidcProviderRequestWritable {
  return {
    name: input.name.trim(),
    issuerUrl: input.issuerUrl.trim(),
    audience: input.audience.trim(),
    jwksUrl: input.jwksUrl.trim(),
    subjectPattern: input.subjectPattern.trim(),
    claimMatches: buildClaimMatchesMap(input.claims),
    principalUserId: input.principalUserId,
    scopes: input.scopes,
    maxTtlSeconds: Math.max(60, Math.min(3600, Math.trunc(input.maxTtlSeconds || 900))),
    enabled: input.enabled,
  };
}

export function buildWorkloadExchangeSnippet(providerName: string, origin: string): string {
  const baseUrl = origin.replace(/\/+$/, '');
  return [
    `# Exchange platform OIDC JWT for a short-lived Arka token`,
    `ARKA_TOKEN=$(arkactl --url ${baseUrl} auth exchange-oidc \\`,
    `  --provider ${providerName} \\`,
    `  --jwt "$OIDC_JWT" --json | jq -er .token)`,
  ].join('\n');
}

// ---------------------------------------------------------------------------
// 5. Build Promotion payload builder
// ---------------------------------------------------------------------------

export function buildPromoteBuildBody(input: {
  sourceRepositoryId: string;
  targetRepositoryId: string;
  comment: string;
  copyProperties: boolean;
  enforcePolicyGate: boolean;
  dryRun: boolean;
  properties: readonly PropertyEntry[];
}): PromoteBuildRequestWritable {
  const validProps = input.properties
    .map((p) => ({ key: p.key.trim(), value: p.value }))
    .filter((p) => isValidPropertyKey(p.key));
  const body: PromoteBuildRequestWritable = {
    sourceRepositoryId: input.sourceRepositoryId,
    targetRepositoryId: input.targetRepositoryId,
    copyProperties: input.copyProperties,
    enforcePolicyGate: input.enforcePolicyGate,
    dryRun: input.dryRun,
  };
  if (input.comment.trim()) body.comment = input.comment.trim();
  if (validProps.length > 0) body.properties = validProps;
  return body;
}
