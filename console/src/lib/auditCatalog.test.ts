import { describe, expect, it } from 'vitest';
import type { AuditEvent, Repository } from '../client/types.gen';
import {
  extractAuditSummary,
  normalizeAuditOutcome,
  resolveActionMeta,
} from './auditCatalog';

const t = (key: string) => key;

function makeEvent(overrides: Partial<AuditEvent>): AuditEvent {
  return {
    id: '00000000-0000-0000-0000-000000000001',
    actor: 'admin',
    action: 'repository.create',
    resourceType: 'repository',
    resourceId: 'repo-1',
    outcome: 'success',
    detail: {},
    requestId: 'req-123456',
    createdAt: '2026-12-21T10:00:00Z',
    ...overrides,
  };
}

describe('auditCatalog', () => {
  it('maps known actions to semantic categories and risk levels', () => {
    expect(resolveActionMeta('user.update').category).toBe('identity');
    expect(resolveActionMeta('auth.access.denied').risk).toBe('critical');
    expect(resolveActionMeta('system.branding.update').category).toBe('platform');
  });

  it('normalizes extended backend outcomes', () => {
    expect(normalizeAuditOutcome('rejected').tone).toBe('warning');
    expect(normalizeAuditOutcome('queued').tone).toBe('info');
    expect(normalizeAuditOutcome('completed').tone).toBe('success');
    expect(normalizeAuditOutcome('failure').tone).toBe('danger');
  });

  it('extracts human-readable resource names and role transitions', () => {
    const view = extractAuditSummary(
      makeEvent({
        action: 'user.update',
        resourceType: 'user',
        resourceId: 'u-1',
        detail: {
          resourceName: 'alice',
          previousRole: 'member',
          role: 'admin',
          passwordReset: true,
          clientIp: '10.0.0.8',
          authMethod: 'session',
        },
      }),
      { t, repoById: new Map<string, Repository>() },
    );

    expect(view.resourceName).toBe('alice');
    expect(view.clientIp).toBe('10.0.0.8');
    expect(view.authMethod).toBe('session');
    expect(view.summary).toContain('member → admin');
    expect(view.summary).toContain('auditField.passwordReset');
  });

  it('falls back gracefully for unknown actions', () => {
    const meta = resolveActionMeta('custom.resource_delete');
    expect(meta.risk).toBe('critical');
    expect(meta.fallbackLabel).toBe('custom resource delete');
  });
});
