import type { AuditEvent, Repository } from '../client/types.gen';
import type { StatusTone } from '../components/ui/StatusBadge';
import type { MessageKey } from './i18n';

export type AuditCategory =
  | 'auth'
  | 'identity'
  | 'repository'
  | 'artifact'
  | 'security'
  | 'platform'
  | 'migration'
  | 'operations';

export type AuditRisk = 'normal' | 'sensitive' | 'critical';

export interface AuditActionMeta {
  action: string;
  category: AuditCategory;
  labelKey: MessageKey;
  risk: AuditRisk;
}

export const AUDIT_CATEGORIES: readonly AuditCategory[] = [
  'auth',
  'identity',
  'repository',
  'artifact',
  'security',
  'platform',
  'migration',
  'operations',
];

export const AUDIT_ACTION_CATALOG: readonly AuditActionMeta[] = [
  // Auth
  { action: 'auth.login', category: 'auth', labelKey: 'auditAction.auth.login', risk: 'normal' },
  { action: 'auth.login.failed', category: 'auth', labelKey: 'auditAction.auth.login.failed', risk: 'sensitive' },
  { action: 'auth.oidc.login', category: 'auth', labelKey: 'auditAction.auth.oidc.login', risk: 'normal' },
  { action: 'auth.password.change', category: 'auth', labelKey: 'auditAction.auth.password.change', risk: 'sensitive' },
  { action: 'auth.authenticate.failed', category: 'auth', labelKey: 'auditAction.auth.authenticate.failed', risk: 'sensitive' },
  { action: 'auth.access.denied', category: 'auth', labelKey: 'auditAction.auth.access.denied', risk: 'critical' },
  { action: 'workload_oidc.token.exchange', category: 'auth', labelKey: 'auditAction.workload_oidc.token.exchange', risk: 'normal' },

  // Identity & RBAC
  { action: 'user.create', category: 'identity', labelKey: 'auditAction.user.create', risk: 'sensitive' },
  { action: 'user.update', category: 'identity', labelKey: 'auditAction.user.update', risk: 'sensitive' },
  { action: 'token.create', category: 'identity', labelKey: 'auditAction.token.create', risk: 'sensitive' },
  { action: 'token.revoke', category: 'identity', labelKey: 'auditAction.token.revoke', risk: 'sensitive' },
  { action: 'team.create', category: 'identity', labelKey: 'auditAction.team.create', risk: 'normal' },
  { action: 'team.update', category: 'identity', labelKey: 'auditAction.team.update', risk: 'sensitive' },
  { action: 'team.delete', category: 'identity', labelKey: 'auditAction.team.delete', risk: 'critical' },
  { action: 'team.member.add', category: 'identity', labelKey: 'auditAction.team.member.add', risk: 'sensitive' },
  { action: 'team.member.remove', category: 'identity', labelKey: 'auditAction.team.member.remove', risk: 'sensitive' },
  { action: 'oidc_provider.upsert', category: 'identity', labelKey: 'auditAction.oidc_provider.upsert', risk: 'sensitive' },
  { action: 'oidc_provider.delete', category: 'identity', labelKey: 'auditAction.oidc_provider.delete', risk: 'critical' },
  { action: 'ldap_provider.upsert', category: 'identity', labelKey: 'auditAction.ldap_provider.upsert', risk: 'sensitive' },
  { action: 'ldap_provider.delete', category: 'identity', labelKey: 'auditAction.ldap_provider.delete', risk: 'critical' },
  { action: 'ldap_provider.test', category: 'identity', labelKey: 'auditAction.ldap_provider.test', risk: 'normal' },
  { action: 'workload_oidc.provider.create', category: 'identity', labelKey: 'auditAction.workload_oidc.provider.create', risk: 'sensitive' },
  { action: 'workload_oidc.provider.update', category: 'identity', labelKey: 'auditAction.workload_oidc.provider.update', risk: 'sensitive' },
  { action: 'workload_oidc.provider.delete', category: 'identity', labelKey: 'auditAction.workload_oidc.provider.delete', risk: 'critical' },
  { action: 'content_selector.create', category: 'identity', labelKey: 'auditAction.content_selector.create', risk: 'normal' },
  { action: 'content_selector.update', category: 'identity', labelKey: 'auditAction.content_selector.update', risk: 'sensitive' },
  { action: 'content_selector.delete', category: 'identity', labelKey: 'auditAction.content_selector.delete', risk: 'critical' },

  // Repository
  { action: 'repository.create', category: 'repository', labelKey: 'auditAction.repository.create', risk: 'normal' },
  { action: 'repository.update', category: 'repository', labelKey: 'auditAction.repository.update', risk: 'sensitive' },
  { action: 'repository.delete', category: 'repository', labelKey: 'auditAction.repository.delete', risk: 'critical' },
  { action: 'repository.promote', category: 'repository', labelKey: 'auditAction.repository.promote', risk: 'sensitive' },
  { action: 'repository.reindex', category: 'repository', labelKey: 'auditAction.repository.reindex', risk: 'normal' },
  { action: 'repository.grant.upsert', category: 'repository', labelKey: 'auditAction.repository.grant.upsert', risk: 'sensitive' },
  { action: 'repository.grant.delete', category: 'repository', labelKey: 'auditAction.repository.grant.delete', risk: 'sensitive' },
  { action: 'repository.quota.exceeded', category: 'repository', labelKey: 'auditAction.repository.quota.exceeded', risk: 'critical' },
  { action: 'repository.quota.warning', category: 'repository', labelKey: 'auditAction.repository.quota.warning', risk: 'sensitive' },
  { action: 'repository.publish.login', category: 'repository', labelKey: 'auditAction.repository.publish.login', risk: 'normal' },
  { action: 'retention.policy.upsert', category: 'repository', labelKey: 'auditAction.retention.policy.upsert', risk: 'sensitive' },
  { action: 'retention.publish', category: 'repository', labelKey: 'auditAction.retention.publish', risk: 'sensitive' },
  { action: 'retention.bindings', category: 'repository', labelKey: 'auditAction.retention.bindings', risk: 'sensitive' },
  { action: 'retention.archive', category: 'repository', labelKey: 'auditAction.retention.archive', risk: 'sensitive' },
  { action: 'retention.reactivate', category: 'repository', labelKey: 'auditAction.retention.reactivate', risk: 'sensitive' },
  { action: 'retention.blocked', category: 'repository', labelKey: 'auditAction.retention.blocked', risk: 'sensitive' },
  { action: 'retention.holds', category: 'repository', labelKey: 'auditAction.retention.holds', risk: 'sensitive' },
  { action: 'repository.quotas', category: 'repository', labelKey: 'auditAction.repository.quotas', risk: 'sensitive' },
  { action: 'retention.run', category: 'repository', labelKey: 'auditAction.retention.run', risk: 'sensitive' },

  // Artifacts & Builds
  { action: 'asset.published', category: 'artifact', labelKey: 'auditAction.asset.published', risk: 'normal' },
  { action: 'asset.deleted', category: 'artifact', labelKey: 'auditAction.asset.deleted', risk: 'critical' },
  { action: 'directory.deleted', category: 'artifact', labelKey: 'auditAction.directory.deleted', risk: 'critical' },
  { action: 'asset.properties.updated', category: 'artifact', labelKey: 'auditAction.asset.properties.updated', risk: 'normal' },
  { action: 'asset.download.presign', category: 'artifact', labelKey: 'auditAction.asset.download.presign', risk: 'normal' },
  { action: 'build.published', category: 'artifact', labelKey: 'auditAction.build.published', risk: 'normal' },
  { action: 'build.promoted', category: 'artifact', labelKey: 'auditAction.build.promoted', risk: 'sensitive' },
  { action: 'build.delete', category: 'artifact', labelKey: 'auditAction.build.delete', risk: 'critical' },

  // Security & Compliance
  { action: 'signing_key.generate', category: 'security', labelKey: 'auditAction.signing_key.generate', risk: 'sensitive' },
  { action: 'signing_key.activate', category: 'security', labelKey: 'auditAction.signing_key.activate', risk: 'sensitive' },
  { action: 'signing_key.delete', category: 'security', labelKey: 'auditAction.signing_key.delete', risk: 'critical' },
  { action: 'security.policy.upsert', category: 'security', labelKey: 'auditAction.security.policy.upsert', risk: 'sensitive' },
  { action: 'license.policy.update', category: 'security', labelKey: 'auditAction.license.policy.update', risk: 'sensitive' },
  { action: 'security.allowlist.create', category: 'security', labelKey: 'auditAction.security.allowlist.create', risk: 'sensitive' },
  { action: 'security.allowlist.delete', category: 'security', labelKey: 'auditAction.security.allowlist.delete', risk: 'sensitive' },
  { action: 'security.sbom.upsert', category: 'security', labelKey: 'auditAction.security.sbom.upsert', risk: 'normal' },
  { action: 'security.sbom.delete', category: 'security', labelKey: 'auditAction.security.sbom.delete', risk: 'sensitive' },
  { action: 'security.signature.attach', category: 'security', labelKey: 'auditAction.security.signature.attach', risk: 'normal' },
  { action: 'security.signature.delete', category: 'security', labelKey: 'auditAction.security.signature.delete', risk: 'sensitive' },
  { action: 'security.scan.trigger', category: 'security', labelKey: 'auditAction.security.scan.trigger', risk: 'normal' },
  { action: 'security.scan.completed', category: 'security', labelKey: 'auditAction.security.scan.completed', risk: 'normal' },
  { action: 'asset.download.quarantined', category: 'security', labelKey: 'auditAction.asset.download.quarantined', risk: 'critical' },
  { action: 'asset.download.license_evaluated', category: 'security', labelKey: 'auditAction.asset.download.license_evaluated', risk: 'normal' },

  // Platform & System
  { action: 'system.branding.update', category: 'platform', labelKey: 'auditAction.system.branding.update', risk: 'normal' },
  { action: 'system.branding.reset', category: 'platform', labelKey: 'auditAction.system.branding.reset', risk: 'normal' },
  { action: 'outbound_proxy.update', category: 'platform', labelKey: 'auditAction.outbound_proxy.update', risk: 'sensitive' },
  { action: 'routing_rule.create', category: 'platform', labelKey: 'auditAction.routing_rule.create', risk: 'normal' },
  { action: 'routing_rule.update', category: 'platform', labelKey: 'auditAction.routing_rule.update', risk: 'sensitive' },
  { action: 'routing_rule.delete', category: 'platform', labelKey: 'auditAction.routing_rule.delete', risk: 'critical' },
  { action: 'webhook.create', category: 'platform', labelKey: 'auditAction.webhook.create', risk: 'normal' },
  { action: 'webhook.update', category: 'platform', labelKey: 'auditAction.webhook.update', risk: 'sensitive' },
  { action: 'webhook.delete', category: 'platform', labelKey: 'auditAction.webhook.delete', risk: 'critical' },
  { action: 'webhook.test', category: 'platform', labelKey: 'auditAction.webhook.test', risk: 'normal' },
  { action: 'webhook.delivery.replay', category: 'platform', labelKey: 'auditAction.webhook.delivery.replay', risk: 'normal' },
  { action: 'audit.export', category: 'platform', labelKey: 'auditAction.audit.export', risk: 'sensitive' },

  // Operations & Storage
  { action: 'storage_pool.create', category: 'operations', labelKey: 'auditAction.storage_pool.create', risk: 'sensitive' },
  { action: 'storage_pool.update', category: 'operations', labelKey: 'auditAction.storage_pool.update', risk: 'sensitive' },
  { action: 'storage_pool.delete', category: 'operations', labelKey: 'auditAction.storage_pool.delete', risk: 'critical' },
  { action: 'storage_pool.test', category: 'operations', labelKey: 'auditAction.storage_pool.test', risk: 'normal' },
  { action: 'blob_gc.run', category: 'operations', labelKey: 'auditAction.blob_gc.run', risk: 'sensitive' },
  { action: 'job.enqueue', category: 'operations', labelKey: 'auditAction.job.enqueue', risk: 'normal' },
  { action: 'job.cancel', category: 'operations', labelKey: 'auditAction.job.cancel', risk: 'normal' },
  { action: 'job.acknowledgement.update', category: 'operations', labelKey: 'auditAction.job.acknowledgement.update', risk: 'normal' },
  { action: 'job.retry', category: 'operations', labelKey: 'auditAction.job.retry', risk: 'normal' },

  // Migration
  { action: 'migration_source.create', category: 'migration', labelKey: 'auditAction.migration_source.create', risk: 'normal' },
  { action: 'migration_source.delete', category: 'migration', labelKey: 'auditAction.migration_source.delete', risk: 'critical' },
  { action: 'migration_source.test', category: 'migration', labelKey: 'auditAction.migration_source.test', risk: 'normal' },
  { action: 'migration_source.preflight', category: 'migration', labelKey: 'auditAction.migration_source.preflight', risk: 'normal' },
  { action: 'migration_source.provision', category: 'migration', labelKey: 'auditAction.migration_source.provision', risk: 'sensitive' },
  { action: 'migration.verify', category: 'migration', labelKey: 'auditAction.migration.verify', risk: 'normal' },
  { action: 'migration_job.start', category: 'migration', labelKey: 'auditAction.migration_job.start', risk: 'normal' },
  { action: 'migration_job.resume', category: 'migration', labelKey: 'auditAction.migration_job.resume', risk: 'normal' },
  { action: 'migration_job.retry_failed', category: 'migration', labelKey: 'auditAction.migration_job.retry_failed', risk: 'normal' },
  { action: 'migration_job.complete', category: 'migration', labelKey: 'auditAction.migration_job.complete', risk: 'normal' },
  { action: 'migration_cutover.sync', category: 'migration', labelKey: 'auditAction.migration_cutover.sync', risk: 'sensitive' },
];

const ACTION_MAP = new Map(AUDIT_ACTION_CATALOG.map((entry) => [entry.action, entry]));

const CATEGORY_LABEL_KEYS: Record<AuditCategory, MessageKey> = {
  auth: 'auditCategory.auth',
  identity: 'auditCategory.identity',
  repository: 'auditCategory.repository',
  artifact: 'auditCategory.artifact',
  security: 'auditCategory.security',
  platform: 'auditCategory.platform',
  migration: 'auditCategory.migration',
  operations: 'auditCategory.operations',
};

export function getCategoryLabelKey(category: AuditCategory): MessageKey {
  return CATEGORY_LABEL_KEYS[category];
}

const RESOURCE_LABEL_KEYS: Record<string, MessageKey> = {
  auth: 'auditResource.auth',
  user: 'auditResource.user',
  team: 'auditResource.team',
  api_token: 'auditResource.api_token',
  oidc_provider: 'auditResource.oidc_provider',
  ldap_provider: 'auditResource.ldap_provider',
  workload_oidc_provider: 'auditResource.workload_oidc_provider',
  content_selector: 'auditResource.content_selector',
  repository: 'auditResource.repository',
  repository_grant: 'auditResource.repository_grant',
  asset: 'auditResource.asset',
  directory: 'auditResource.directory',
  build: 'auditResource.build',
  signing_key: 'auditResource.signing_key',
  quarantine_allowlist: 'auditResource.quarantine_allowlist',
  asset_sbom: 'auditResource.asset_sbom',
  asset_signature: 'auditResource.asset_signature',
  vulnerability_scan: 'auditResource.vulnerability_scan',
  storage_pool: 'auditResource.storage_pool',
  blob_gc: 'auditResource.blob_gc',
  job: 'auditResource.job',
  outbound_proxy: 'auditResource.outbound_proxy',
  routing_rule: 'auditResource.routing_rule',
  webhook: 'auditResource.webhook',
  webhook_delivery: 'auditResource.webhook_delivery',
  system_branding: 'auditResource.system_branding',
  migration_source: 'auditResource.migration_source',
  migration_job: 'auditResource.migration_job',
  audit: 'auditResource.audit',
  api: 'auditResource.api',
};

export function resolveActionMeta(action: string): {
  category: AuditCategory;
  labelKey?: MessageKey;
  fallbackLabel: string;
  risk: AuditRisk;
} {
  const known = ACTION_MAP.get(action);
  if (known) {
    return {
      category: known.category,
      labelKey: known.labelKey,
      fallbackLabel: action,
      risk: known.risk,
    };
  }
  const base = action.endsWith('.attempt') ? action.slice(0, -'.attempt'.length) : '';
  const baseMatch = base ? ACTION_MAP.get(base) : undefined;
  if (baseMatch) {
    return {
      category: baseMatch.category,
      labelKey: baseMatch.labelKey,
      fallbackLabel: action,
      risk: baseMatch.risk,
    };
  }
  const lower = action.toLowerCase();
  const category: AuditCategory = lower.startsWith('auth.')
    ? 'auth'
    : lower.startsWith('repository.') || lower.startsWith('retention.')
      ? 'repository'
      : lower.startsWith('asset.') || lower.startsWith('directory.') || lower.startsWith('build.')
        ? 'artifact'
        : lower.startsWith('security.') || lower.startsWith('license.') || lower.startsWith('signing_key.')
          ? 'security'
          : lower.startsWith('migration')
            ? 'migration'
            : lower.startsWith('storage_pool.') || lower.startsWith('blob_gc.') || lower.startsWith('job.')
              ? 'operations'
              : lower.startsWith('user.') || lower.startsWith('team.') || lower.startsWith('token.')
                ? 'identity'
                : 'platform';
  return {
    category,
    fallbackLabel: action.replace(/[._]/g, ' '),
    risk: lower.includes('delete') || lower.includes('revoke') ? 'critical' : 'normal',
  };
}

export function getResourceLabelKey(resourceType: string): MessageKey | undefined {
  return RESOURCE_LABEL_KEYS[resourceType];
}

export function categoryTone(category: AuditCategory): StatusTone {
  switch (category) {
    case 'auth':
    case 'security':
      return 'warning';
    case 'identity':
      return 'info';
    case 'repository':
    case 'artifact':
      return 'success';
    case 'platform':
    case 'operations':
    case 'migration':
    default:
      return 'neutral';
  }
}

export function normalizeAuditOutcome(outcome: string): {
  tone: StatusTone;
  labelKey: MessageKey;
} {
  const lower = outcome.trim().toLowerCase();
  if (lower === 'success' || lower === 'succeeded' || lower === 'completed' || lower === 'allowed') {
    return { tone: 'success', labelKey: 'audits.outcomeSuccess' };
  }
  if (lower === 'denied' || lower === 'rejected' || lower === 'blocked') {
    return { tone: 'warning', labelKey: 'audits.outcomeDenied' };
  }
  if (lower === 'warning' || lower === 'partial') {
    return { tone: 'warning', labelKey: 'audits.outcomeWarning' };
  }
  if (lower === 'queued' || lower === 'pending' || lower === 'running') {
    return { tone: 'info', labelKey: 'audits.outcomeQueued' };
  }
  return { tone: 'danger', labelKey: 'audits.outcomeFailed' };
}

function asRecord(value: unknown): Record<string, unknown> {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    return value as Record<string, unknown>;
  }
  return {};
}

function readString(detail: Record<string, unknown>, ...keys: string[]): string {
  for (const key of keys) {
    const v = detail[key];
    if (typeof v === 'string' && v.trim() !== '') {
      return v.trim();
    }
  }
  return '';
}

export interface AuditFact {
  label: string;
  value: string;
  mono?: boolean;
}

export interface AuditSummaryView {
  resourceName: string;
  summary: string;
  clientIp: string;
  authMethod: string;
  facts: AuditFact[];
}

type TranslateFn = (key: MessageKey, vars?: Record<string, string | number>) => string;

export function extractAuditSummary(
  ev: AuditEvent,
  opts: { t: TranslateFn; repoById: Map<string, Repository> },
): AuditSummaryView {
  const { t, repoById } = opts;
  const detail = asRecord(ev.detail);
  const linkedRepo = ev.resourceType === 'repository' && ev.resourceId ? repoById.get(ev.resourceId) : undefined;

  const resourceName =
    readString(detail, 'resourceName', 'name', 'username', 'path', 'provider', 'siteName') ||
    linkedRepo?.name ||
    (ev.resourceId && ev.resourceId !== 'global' ? ev.resourceId.slice(0, 12) : '—');

  const clientIp = readString(detail, 'clientIp', 'clientIP');
  const authMethod = readString(detail, 'authMethod');

  const parts: string[] = [];
  const prevRole = readString(detail, 'previousRole');
  const role = readString(detail, 'role');
  if (prevRole && role && prevRole !== role) {
    parts.push(`${t('auditField.role')}: ${prevRole} → ${role}`);
  } else if (role) {
    parts.push(`${t('auditField.role')}: ${role}`);
  }

  const prevPolicy = readString(detail, 'previousWritePolicy');
  const writePolicy = readString(detail, 'writePolicy');
  if (prevPolicy && writePolicy && prevPolicy !== writePolicy) {
    parts.push(`${t('auditField.writePolicy')}: ${prevPolicy} → ${writePolicy}`);
  } else if (writePolicy) {
    parts.push(`${t('auditField.writePolicy')}: ${writePolicy}`);
  }

  if (detail.passwordReset === true) {
    parts.push(t('auditField.passwordReset'));
  }
  if (detail.disabledChanged === true) {
    parts.push(detail.disabled ? t('auditField.accountDisabled') : t('auditField.accountEnabled'));
  }
  if (detail.lightLogoUpdated === true || detail.darkLogoUpdated === true) {
    parts.push(t('auditField.logoUpdated'));
  }
  if (detail.lightLogoCleared === true || detail.darkLogoCleared === true) {
    parts.push(t('auditField.logoCleared'));
  }

  const reason = readString(detail, 'reason');
  if (reason) parts.push(reason);

  const method = readString(detail, 'method');
  const reqPath = readString(detail, 'path');
  if (parts.length === 0 && method && reqPath && ev.action === 'auth.access.denied') {
    parts.push(`${method} ${reqPath}`);
  } else if (parts.length === 0 && method && reqPath && ev.action === 'auth.authenticate.failed') {
    parts.push(`${method} ${reqPath}`);
  }

  const format = readString(detail, 'format');
  if (format && ev.action === 'audit.export') {
    parts.push(format.toUpperCase());
  }

  const driver = readString(detail, 'driver');
  if (driver) parts.push(`${t('auditField.driver')}: ${driver}`);

  const prefix = readString(detail, 'prefix');
  if (prefix) parts.push(`arkat_${prefix}…`);

  const url = readString(detail, 'url');
  if (url) parts.push(url);

  const issuerUrl = readString(detail, 'issuerUrl');
  if (issuerUrl) parts.push(issuerUrl);

  const host = readString(detail, 'host');
  if (host) parts.push(host);

  const algorithm = readString(detail, 'algorithm');
  if (algorithm) parts.push(algorithm);

  const siteName = readString(detail, 'siteName');
  if (siteName && ev.action === 'system.branding.update') {
    parts.unshift(`${t('auditField.siteName')}: ${siteName}`);
  }

  const facts: AuditFact[] = [];
  const DETAIL_FIELD_KEYS: Record<string, MessageKey> = {
    role: 'auditField.role',
    previousRole: 'auditField.previousRole',
    writePolicy: 'auditField.writePolicy',
    previousWritePolicy: 'auditField.previousWritePolicy',
    passwordReset: 'auditField.passwordReset',
    driver: 'auditField.driver',
    siteName: 'auditField.siteName',
    subtitle: 'auditField.subtitle',
    updatedLightLogo: 'auditField.updatedLightLogo',
    updatedDarkLogo: 'auditField.updatedDarkLogo',
    clearedLightLogo: 'auditField.clearedLightLogo',
    clearedDarkLogo: 'auditField.clearedDarkLogo',
    lightLogoUpdated: 'auditField.lightLogoUpdated',
    darkLogoUpdated: 'auditField.darkLogoUpdated',
    lightLogoCleared: 'auditField.lightLogoCleared',
    darkLogoCleared: 'auditField.darkLogoCleared',
    method: 'auditField.method',
    path: 'auditField.path',
    statusCode: 'auditField.statusCode',
    reason: 'auditField.reason',
    provider: 'auditField.provider',
    scopes: 'auditField.scopes',
    expiresAt: 'auditField.expiresAt',
    sourceRepository: 'auditField.sourceRepository',
    targetRepository: 'auditField.targetRepository',
    promotedCount: 'auditField.promotedCount',
    skippedCount: 'auditField.skippedCount',
    format: 'auditField.format',
    type: 'auditField.type',
    memberUsername: 'auditField.memberUsername',
    issuerUrl: 'auditField.issuerUrl',
    maxTtlSeconds: 'auditField.maxTtlSeconds',
    algorithm: 'auditField.algorithm',
    dryRun: 'auditField.dryRun',
    durationMs: 'auditField.durationMs',
    username: 'auditField.username',
    disabled: 'auditField.disabled',
    keepLastVersions: 'auditField.keepLastVersions',
    maxAgeDays: 'auditField.maxAgeDays',
    resourceName: 'auditField.resourceName',
    url: 'auditField.url',
    host: 'auditField.host',
    prefix: 'auditField.prefix',
  };
  const skipKeys = new Set(['resourceName', 'clientIp', 'clientIP', 'authMethod']);
  for (const [k, v] of Object.entries(detail)) {
    if (skipKeys.has(k) || v === null || v === undefined || v === '') continue;
    let display: string;
    if (typeof v === 'boolean') display = v ? t('common.yes') : t('common.no');
    else if (typeof v === 'string' || typeof v === 'number') display = String(v);
    else if (Array.isArray(v)) display = v.join(', ');
    else continue;
    if (display.length > 140) display = `${display.slice(0, 140)}…`;
    const labelKey = DETAIL_FIELD_KEYS[k];
    facts.push({ label: labelKey ? t(labelKey) : k, value: display, mono: k.toLowerCase().includes('id') || k === 'path' || k === 'url' || k === 'issuerUrl' });
  }

  return {
    resourceName,
    summary: parts.slice(0, 2).join(' · '),
    clientIp,
    authMethod,
    facts,
  };
}
