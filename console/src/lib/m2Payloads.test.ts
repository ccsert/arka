import { describe, expect, it } from 'vitest';
import {
  ALL_CAPABILITIES,
  buildContentSelectorInput,
  buildProxyGovernancePatch,
  buildRoutingRuleDraftTestRequest,
  buildRoutingRuleInput,
  buildSelectorPreviewRequest,
  buildUpdateOutboundProxyBody,
  buildUpsertGrantBody,
  canAccessAuditsPage,
  canAccessPlatformPage,
  canManageContentSelectors,
  extractProxyGovernanceFormValues,
  hasCapability,
  hasRepoAction,
  isPlatformAdmin,
  needsDisableOutboundProxyConfirm,
  parseHostList,
  parseLineList,
  validateSystemBypassHosts,
  willClearOutboundProxyPasswordOnIdentityChange,
} from './m2Payloads';

describe('M2 capability & repository action gates', () => {
  it('grants platform admins all 6 capabilities and denies anonymous users', () => {
    const admin = { authenticated: true, role: 'admin', capabilities: [] };
    for (const cap of ALL_CAPABILITIES) {
      expect(hasCapability(admin, cap)).toBe(true);
    }
    expect(isPlatformAdmin(admin)).toBe(true);
    expect(canAccessPlatformPage(admin)).toBe(true);
    expect(canAccessAuditsPage(admin)).toBe(true);
    expect(canManageContentSelectors(admin)).toBe(true);

    const anon = { authenticated: false, role: 'admin', capabilities: ['audit:read'] };
    expect(isPlatformAdmin(anon)).toBe(false);
    expect(hasCapability(anon, 'audit:read')).toBe(false);
    expect(hasCapability(null, 'routing:manage')).toBe(false);
  });

  it('evaluates member capabilities fail-closed', () => {
    const auditor = { authenticated: true, role: 'member', capabilities: ['audit:read'] };
    expect(hasCapability(auditor, 'audit:read')).toBe(true);
    expect(hasCapability(auditor, 'routing:manage')).toBe(false);
    expect(canAccessAuditsPage(auditor)).toBe(true);
    expect(canAccessPlatformPage(auditor)).toBe(false);
    expect(canManageContentSelectors(auditor)).toBe(false);

    const routingManager = {
      authenticated: true,
      role: 'member',
      capabilities: ['routing:manage', 'selector:manage'],
    };
    expect(canAccessPlatformPage(routingManager)).toBe(true);
    expect(canManageContentSelectors(routingManager)).toBe(true);
    expect(canAccessAuditsPage(routingManager)).toBe(false);

    const nullCaps = { authenticated: true, role: 'member', capabilities: null };
    expect(hasCapability(nullCaps, 'repo:admin')).toBe(false);
  });

  it('treats missing or null allowedActions as empty (fail-closed)', () => {
    expect(hasRepoAction(undefined, 'read')).toBe(false);
    expect(hasRepoAction({}, 'read')).toBe(false);
    expect(hasRepoAction({ allowedActions: null }, 'write')).toBe(false);
    expect(hasRepoAction({ allowedActions: ['read'] }, 'read')).toBe(true);
    expect(hasRepoAction({ allowedActions: ['read'] }, 'write')).toBe(false);
    expect(hasRepoAction({ allowedActions: ['read', 'write', 'admin'] }, 'admin')).toBe(true);
  });
});

describe('Routing rule payloads & draft test requests', () => {
  it('parses multiline RE2 matchers and omits blank description', () => {
    expect(parseLineList('  ^/com/.* \n\n ^/org/.* \r\n')).toEqual(['^/com/.*', '^/org/.*']);

    const body = buildRoutingRuleInput({
      name: '  block-internal  ',
      description: '   ',
      mode: 'block',
      matchersText: '^/com/company/secret/.*\n\n^/internal/.*',
    });
    expect(body).toEqual({
      name: 'block-internal',
      mode: 'block',
      matchers: ['^/com/company/secret/.*', '^/internal/.*'],
    });
    expect('description' in body).toBe(false);

    const draftReq = buildRoutingRuleDraftTestRequest({
      path: ' /query?denied=1 ',
      mode: 'block',
      matchersText: '^/query\\?denied=1$',
    });
    expect(draftReq).toEqual({
      path: '/query?denied=1',
      draft: {
        mode: 'block',
        matchers: ['^/query\\?denied=1$'],
      },
    });
  });
});

describe('System outbound proxy payloads & password semantics', () => {
  it('rejects standalone wildcard in system bypass hosts', () => {
    expect(parseHostList('localhost, 127.0.0.1\n*.internal.corp')).toEqual([
      'localhost',
      '127.0.0.1',
      '*.internal.corp',
    ]);
    expect(validateSystemBypassHosts(['localhost', '*.example.org'])).toBeNull();
    expect(validateSystemBypassHosts(['localhost', '*'])).toBe('wildcard_forbidden');
    expect(validateSystemBypassHosts(Array.from({ length: 65 }, (_, i) => `h${i}.corp`))).toBe('too_many');
  });

  it('omits blank password to retain stored secret, sends empty string to clear, and drops creds when disabled', () => {
    const keep = buildUpdateOutboundProxyBody({
      url: 'http://proxy.corp:8080',
      username: 'svc',
      password: '',
      clearPassword: false,
      bypassHostsText: 'localhost\n*.corp.local',
    });
    expect(keep).toEqual({
      url: 'http://proxy.corp:8080',
      username: 'svc',
      bypassHosts: ['localhost', '*.corp.local'],
    });
    expect('password' in keep).toBe(false);

    const cleared = buildUpdateOutboundProxyBody({
      url: 'http://proxy.corp:8080',
      username: 'svc',
      password: 'ignored-when-clear',
      clearPassword: true,
      bypassHostsText: '',
    });
    expect(cleared).toEqual({
      url: 'http://proxy.corp:8080',
      username: 'svc',
      password: '',
      bypassHosts: [],
    });

    const disabled = buildUpdateOutboundProxyBody({
      url: '   ',
      username: 'svc',
      password: 'secret',
      clearPassword: false,
      bypassHostsText: '',
    });
    expect(disabled).toEqual({
      url: '',
      bypassHosts: [],
    });
    expect('username' in disabled).toBe(false);
    expect('password' in disabled).toBe(false);
  });

  it('detects identity changes that clear stored password and disable confirmation when repos inherit', () => {
    const initial = {
      url: 'http://proxy.corp:8080',
      username: 'svc',
      hasPassword: true,
      repositoryCount: 3,
    };

    expect(
      willClearOutboundProxyPasswordOnIdentityChange(initial, {
        url: 'http://proxy.corp:8080',
        username: 'svc',
        password: '',
        clearPassword: false,
      }),
    ).toBe(false);

    expect(
      willClearOutboundProxyPasswordOnIdentityChange(initial, {
        url: 'http://proxy2.corp:8080',
        username: 'svc',
        password: '',
        clearPassword: false,
      }),
    ).toBe(true);

    expect(
      willClearOutboundProxyPasswordOnIdentityChange(initial, {
        url: 'http://proxy.corp:8080',
        username: 'svc-new',
        password: '',
        clearPassword: false,
      }),
    ).toBe(true);

    expect(
      willClearOutboundProxyPasswordOnIdentityChange(initial, {
        url: 'http://proxy2.corp:8080',
        username: 'svc',
        password: 'new-password',
        clearPassword: false,
      }),
    ).toBe(false);

    expect(needsDisableOutboundProxyConfirm(initial, '')).toBe(true);
    expect(needsDisableOutboundProxyConfirm({ ...initial, repositoryCount: 0 }, '')).toBe(false);
    expect(needsDisableOutboundProxyConfirm(initial, 'http://proxy.corp:8080')).toBe(false);
  });
});

describe('Proxy governance dirty-field-only PATCH builder', () => {
  const baseRepo = {
    format: 'pypi',
    type: 'proxy' as const,
    routingRuleId: 'rule-1',
    proxyPolicy: {
      outboundBlocked: false,
      minimumReleaseAgeMinutes: 1440,
      allowedRedirectHosts: ['files.pythonhosted.org'],
      remoteIndexPath: 'simple/',
    },
  };

  it('returns null when no governance field changed and preserves legacy unset outboundProxyMode', () => {
    const form = extractProxyGovernanceFormValues(baseRepo);
    expect(form.outboundProxyMode).toBe('');
    expect(buildProxyGovernancePatch(baseRepo, form)).toBeNull();
  });

  it('emits only dirty fields, unbinds routingRuleId with empty string, and clears redirect hosts with []', () => {
    const form = extractProxyGovernanceFormValues(baseRepo);
    const patch = buildProxyGovernancePatch(baseRepo, {
      ...form,
      routingRuleId: '',
      outboundBlocked: true,
      allowedRedirectHostsText: '',
    });
    expect(patch).toEqual({
      routingRuleId: '',
      proxyPolicy: {
        outboundBlocked: true,
        allowedRedirectHosts: [],
      },
    });
    expect(patch?.proxyPolicy && 'outboundProxyMode' in patch.proxyPolicy).toBe(false);
    expect(patch?.proxyPolicy && 'minimumReleaseAgeMinutes' in patch.proxyPolicy).toBe(false);
    expect(patch?.proxyPolicy && 'remoteIndexPath' in patch.proxyPolicy).toBe(false);
  });

  it('only sends remoteIndexPath for pypi repositories', () => {
    const mavenRepo = {
      format: 'maven',
      type: 'proxy' as const,
      proxyPolicy: {},
    };
    const form = extractProxyGovernanceFormValues(mavenRepo);
    expect(
      buildProxyGovernancePatch(mavenRepo, {
        ...form,
        remoteIndexPath: 'whl/cu121',
      }),
    ).toBeNull();

    const pypiPatch = buildProxyGovernancePatch(baseRepo, {
      ...extractProxyGovernanceFormValues(baseRepo),
      remoteIndexPath: 'whl/cu121',
      outboundProxyMode: 'inherit',
    });
    expect(pypiPatch).toEqual({
      proxyPolicy: {
        remoteIndexPath: 'whl/cu121',
        outboundProxyMode: 'inherit',
      },
    });
  });
});

describe('Content selectors & repository grants payloads', () => {
  it('builds selector input and preview request', () => {
    expect(
      buildContentSelectorInput({
        name: ' maven-corp ',
        description: '',
        expression: ' format == "maven2" and path =^ "/com/example/" ',
      }),
    ).toEqual({
      name: 'maven-corp',
      expression: 'format == "maven2" and path =^ "/com/example/"',
    });

    expect(
      buildSelectorPreviewRequest({
        repositoryId: 'repo-1',
        expression: ' path =^ "/releases/" ',
      }),
    ).toEqual({
      repositoryId: 'repo-1',
      expression: 'path =^ "/releases/"',
    });
  });

  it('strips pathPrefix and selectorId for admin grants and supports both on read/write', () => {
    expect(
      buildUpsertGrantBody({
        subjectType: 'team',
        targetId: 'team-1',
        permission: 'admin',
        pathPrefix: '/releases/',
        selectorId: 'sel-1',
      }),
    ).toEqual({
      teamId: 'team-1',
      permission: 'admin',
    });

    expect(
      buildUpsertGrantBody({
        subjectType: 'user',
        targetId: 'user-1',
        permission: 'read',
        pathPrefix: '/releases/',
        selectorId: 'sel-1',
      }),
    ).toEqual({
      userId: 'user-1',
      permission: 'read',
      pathPrefix: '/releases/',
      selectorId: 'sel-1',
    });

    expect(
      buildUpsertGrantBody({
        subjectType: 'user',
        targetId: 'user-1',
        permission: 'write',
        pathPrefix: '',
        selectorId: '__none__',
      }),
    ).toEqual({
      userId: 'user-1',
      permission: 'write',
    });
  });
});
