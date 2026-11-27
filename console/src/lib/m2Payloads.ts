import type {
  ContentSelectorInput,
  CurrentPrincipal,
  OutboundProxy,
  ProxyPolicy,
  ProxyPolicyPatch,
  Repository,
  RoutingRuleInput,
  RoutingRuleTestRequest,
  SelectorPreviewRequest,
  UpdateOutboundProxyRequestWritable,
  UpdateRepositoryRequestWritable,
  UpsertGrantRequest,
} from '../client/types.gen';

export const ALL_CAPABILITIES = [
  'audit:read',
  'routing:manage',
  'selector:manage',
  'repo:admin',
  'security:scan:read',
  'security:waiver:manage',
] as const;

export type Capability = (typeof ALL_CAPABILITIES)[number];
export type RepoAction = 'read' | 'write' | 'admin';
export type RoutingMode = 'allow' | 'block';
export type OutboundProxyMode = 'inherit' | 'repo' | 'direct';

export const COOLDOWN_HIGHLIGHT_FORMATS = new Set(['npm', 'maven', 'pypi', 'go']);

export const RELEASE_AGE_PRESETS = [
  { key: 'off', minutes: 0 },
  { key: '24h', minutes: 1440 },
  { key: '48h', minutes: 2880 },
  { key: '7d', minutes: 10080 },
] as const;

/**
 * Returns true only for an authenticated global platform administrator.
 */
export function isPlatformAdmin(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role'> | null | undefined,
): boolean {
  return Boolean(principal?.authenticated && principal.role === 'admin');
}

/**
 * Fail-closed capability check.
 * Platform administrators implicitly hold all 6 capabilities;
 * authenticated members hold the deduplicated union returned in `principal.capabilities`.
 */
export function hasCapability(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role' | 'capabilities'> | null | undefined,
  cap: Capability,
): boolean {
  if (!principal?.authenticated) return false;
  if (principal.role === 'admin') return true;
  return Array.isArray(principal.capabilities) && principal.capabilities.includes(cap);
}

export function canAccessPlatformPage(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role' | 'capabilities'> | null | undefined,
): boolean {
  return isPlatformAdmin(principal) || hasCapability(principal, 'routing:manage');
}

export function canAccessAuditsPage(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role' | 'capabilities'> | null | undefined,
): boolean {
  return isPlatformAdmin(principal) || hasCapability(principal, 'audit:read');
}

export function canManageContentSelectors(
  principal: Pick<CurrentPrincipal, 'authenticated' | 'role' | 'capabilities'> | null | undefined,
): boolean {
  return isPlatformAdmin(principal) || hasCapability(principal, 'selector:manage');
}

/**
 * Fail-closed repository action check based on server-computed `repo.allowedActions`.
 * Missing or null `allowedActions` is treated as empty.
 */
export function hasRepoAction(
  repo: Pick<Repository, 'allowedActions'> | null | undefined,
  action: RepoAction,
): boolean {
  if (!repo || !Array.isArray(repo.allowedActions)) return false;
  return repo.allowedActions.includes(action);
}

/**
 * Splits multiline (or optionally comma-separated) text into trimmed non-empty lines.
 */
export function parseLineList(raw: string): string[] {
  return raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
}

/**
 * Splits host entries separated by newlines or commas, trimming whitespace and preserving order.
 */
export function parseHostList(raw: string): string[] {
  return raw
    .split(/[\r\n,]+/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

export function buildRoutingRuleInput(values: {
  name: string;
  description: string;
  mode: RoutingMode;
  matchersText: string;
}): RoutingRuleInput {
  const description = values.description.trim();
  const body: RoutingRuleInput = {
    name: values.name.trim(),
    mode: values.mode,
    matchers: parseLineList(values.matchersText),
  };
  if (description) {
    body.description = description;
  }
  return body;
}

export function buildRoutingRuleDraftTestRequest(values: {
  path: string;
  mode: RoutingMode;
  matchersText: string;
}): RoutingRuleTestRequest {
  return {
    path: values.path.trim(),
    draft: {
      mode: values.mode,
      matchers: parseLineList(values.matchersText),
    },
  };
}

export interface OutboundProxyFormValues {
  url: string;
  username: string;
  password: string;
  clearPassword: boolean;
  bypassHostsText: string;
}

export function validateSystemBypassHosts(hosts: readonly string[]): 'wildcard_forbidden' | 'too_many' | null {
  if (hosts.length > 64) return 'too_many';
  if (hosts.some((h) => h.trim() === '*')) return 'wildcard_forbidden';
  return null;
}

/**
 * Returns true if changing URL or username will cause the server to drop the stored
 * system outbound proxy password when `password` is left blank.
 */
export function willClearOutboundProxyPasswordOnIdentityChange(
  initial: Pick<OutboundProxy, 'url' | 'username' | 'hasPassword'> | null | undefined,
  values: Pick<OutboundProxyFormValues, 'url' | 'username' | 'password' | 'clearPassword'>,
): boolean {
  if (!initial?.hasPassword) return false;
  if (values.clearPassword || values.password.length > 0) return false;
  const nextUrl = values.url.trim();
  const nextUser = values.username.trim();
  if (!nextUrl) return true;
  return nextUrl !== initial.url.trim() || nextUser !== (initial.username ?? '').trim();
}

export function needsDisableOutboundProxyConfirm(
  initial: Pick<OutboundProxy, 'url' | 'repositoryCount'> | null | undefined,
  nextUrl: string,
): boolean {
  if (!initial) return false;
  return initial.url.trim().length > 0 && nextUrl.trim().length === 0 && initial.repositoryCount > 0;
}

/**
 * Builds PUT /platform/outbound-proxy payload.
 * - url === "" disables global proxy (clears username/password).
 * - password omitted keeps existing password when URL & username are unchanged.
 * - clearPassword === true sends explicit password: "".
 * - bypassHosts always sent as an array so clearing empties it on the server.
 */
export function buildUpdateOutboundProxyBody(
  values: OutboundProxyFormValues,
): UpdateOutboundProxyRequestWritable {
  const url = values.url.trim();
  const bypassHosts = parseHostList(values.bypassHostsText);

  if (!url) {
    return {
      url: '',
      bypassHosts,
    };
  }

  const body: UpdateOutboundProxyRequestWritable = {
    url,
    bypassHosts,
  };

  const username = values.username.trim();
  if (username) {
    body.username = username;
  }

  if (values.clearPassword) {
    body.password = '';
  } else if (values.password.length > 0) {
    body.password = values.password;
  }

  return body;
}

export interface ProxyGovernanceFormValues {
  routingRuleId: string; // '' means unbound
  outboundBlocked: boolean;
  outboundProxyMode: '' | OutboundProxyMode; // '' means legacy unset
  minimumReleaseAgeMinutes: number;
  allowedRedirectHostsText: string;
  remoteIndexPath: string;
}

export function extractProxyGovernanceFormValues(
  repo: Pick<Repository, 'routingRuleId' | 'proxyPolicy'>,
): ProxyGovernanceFormValues {
  const policy: ProxyPolicy = repo.proxyPolicy ?? {};
  return {
    routingRuleId: repo.routingRuleId ?? '',
    outboundBlocked: Boolean(policy.outboundBlocked),
    outboundProxyMode: policy.outboundProxyMode ?? '',
    minimumReleaseAgeMinutes: policy.minimumReleaseAgeMinutes ?? 0,
    allowedRedirectHostsText: (policy.allowedRedirectHosts ?? []).join('\n'),
    remoteIndexPath: policy.remoteIndexPath ?? '',
  };
}

function stringArraysEqual(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i += 1) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

/**
 * Builds a minimal PATCH /repositories/{id} body containing ONLY dirty proxy governance fields.
 * Returns null if nothing changed.
 */
export function buildProxyGovernancePatch(
  repo: Pick<Repository, 'format' | 'type' | 'routingRuleId' | 'proxyPolicy'>,
  values: ProxyGovernanceFormValues,
): Pick<UpdateRepositoryRequestWritable, 'routingRuleId' | 'proxyPolicy'> | null {
  if (repo.type !== 'proxy') return null;

  const initialPolicy: ProxyPolicy = repo.proxyPolicy ?? {};
  const patch: Pick<UpdateRepositoryRequestWritable, 'routingRuleId' | 'proxyPolicy'> = {};
  let hasAnyChange = false;

  const initialRuleId = repo.routingRuleId ?? '';
  const nextRuleId = values.routingRuleId.trim();
  if (nextRuleId !== initialRuleId) {
    patch.routingRuleId = nextRuleId; // '' explicitly unbinds
    hasAnyChange = true;
  }

  const policyPatch: ProxyPolicyPatch = {};
  let hasPolicyChange = false;

  const initialBlocked = Boolean(initialPolicy.outboundBlocked);
  if (values.outboundBlocked !== initialBlocked) {
    policyPatch.outboundBlocked = values.outboundBlocked;
    hasPolicyChange = true;
  }

  const initialProxyMode = initialPolicy.outboundProxyMode ?? '';
  if (values.outboundProxyMode !== '' && values.outboundProxyMode !== initialProxyMode) {
    policyPatch.outboundProxyMode = values.outboundProxyMode;
    hasPolicyChange = true;
  }

  const initialAge = initialPolicy.minimumReleaseAgeMinutes ?? 0;
  const nextAge = Math.max(0, Math.floor(values.minimumReleaseAgeMinutes || 0));
  if (nextAge !== initialAge) {
    policyPatch.minimumReleaseAgeMinutes = nextAge;
    hasPolicyChange = true;
  }

  const initialHosts = initialPolicy.allowedRedirectHosts ?? [];
  const nextHosts = parseHostList(values.allowedRedirectHostsText);
  if (!stringArraysEqual(initialHosts, nextHosts)) {
    policyPatch.allowedRedirectHosts = nextHosts;
    hasPolicyChange = true;
  }

  if (repo.format === 'pypi') {
    const initialIndexPath = initialPolicy.remoteIndexPath ?? '';
    const nextIndexPath = values.remoteIndexPath.trim();
    if (nextIndexPath !== initialIndexPath) {
      policyPatch.remoteIndexPath = nextIndexPath;
      hasPolicyChange = true;
    }
  }

  if (hasPolicyChange) {
    patch.proxyPolicy = policyPatch;
    hasAnyChange = true;
  }

  return hasAnyChange ? patch : null;
}

export function buildContentSelectorInput(values: {
  name: string;
  description: string;
  expression: string;
}): ContentSelectorInput {
  const description = values.description.trim();
  const body: ContentSelectorInput = {
    name: values.name.trim(),
    expression: values.expression.trim(),
  };
  if (description) {
    body.description = description;
  }
  return body;
}

export function buildSelectorPreviewRequest(values: {
  repositoryId: string;
  expression: string;
}): SelectorPreviewRequest {
  return {
    repositoryId: values.repositoryId,
    expression: values.expression.trim(),
  };
}

export function buildUpsertGrantBody(values: {
  subjectType: 'user' | 'team';
  targetId: string;
  permission: 'read' | 'write' | 'admin';
  pathPrefix: string;
  selectorId: string;
}): UpsertGrantRequest {
  const body: UpsertGrantRequest = {
    permission: values.permission,
  };
  if (values.subjectType === 'team') {
    body.teamId = values.targetId.trim();
  } else {
    body.userId = values.targetId.trim();
  }
  if (values.permission !== 'admin') {
    const prefix = values.pathPrefix.trim();
    const selector = values.selectorId.trim();
    if (prefix) body.pathPrefix = prefix;
    if (selector && selector !== '__none__') body.selectorId = selector;
  }
  return body;
}
