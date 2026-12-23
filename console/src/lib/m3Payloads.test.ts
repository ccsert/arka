import { describe, expect, it } from 'vitest';
import type { FormatDescriptor } from '../client/types.gen';
import {
  buildCutoverCheckCliCommand,
  buildDeleteDirectoryBody,
  buildRetryAllFailedAssetsBody,
  buildRetrySelectedFailedBody,
  buildStartMigrationJobBody,
  buildSyncCutoverBody,
  canConfirmDirectoryDelete,
  canRetrySelectedFailedItems,
  canShowDirectoryDeleteEntry,
  canViewNexus3Compat,
  getNexus3CompatRouteKey,
  isDirectoryDeletePreviewBlocked,
  isMigrationJobTerminal,
  isPathWithinDirectoryPrefix,
  resolveCutoverDryRunState,
  supportsMigrationCutover,
} from './m3Payloads';

const SAMPLE_FORMATS: FormatDescriptor[] = [
  {
    name: 'maven',
    displayName: 'Maven 2',
    description: 'Maven repository',
    capabilities: { hosted: true, proxy: true, group: true, nexusPathCompat: true, hostedDirectoryDelete: true },
  },
  {
    name: 'raw',
    displayName: 'Raw',
    description: 'Raw files',
    capabilities: { hosted: true, proxy: true, group: true, nexusPathCompat: true, hostedDirectoryDelete: true },
  },
  {
    name: 'oci',
    displayName: 'OCI / Docker',
    description: 'Container images',
    capabilities: { hosted: true, proxy: true, group: true, nexusPathCompat: false, hostedDirectoryDelete: false },
  },
  {
    name: 'gitlfs',
    displayName: 'Git LFS',
    description: 'Git LFS storage',
    capabilities: { hosted: true, proxy: false, group: false, nexusPathCompat: false, hostedDirectoryDelete: false },
  },
];

describe('m3Payloads — migration cutover & dryRun mutex', () => {
  it('allows cutover only for nexus3 driver', () => {
    expect(supportsMigrationCutover('nexus3')).toBe(true);
    expect(supportsMigrationCutover('arka')).toBe(false);
    expect(supportsMigrationCutover(undefined)).toBe(false);
  });

  it('forces dryRun off when cutover is enabled on nexus3', () => {
    expect(resolveCutoverDryRunState({ cutover: false, dryRun: true }, { cutover: true }, true)).toEqual({
      cutover: true,
      dryRun: false,
    });
    expect(resolveCutoverDryRunState({ cutover: true, dryRun: false }, { dryRun: true }, true)).toEqual({
      cutover: true,
      dryRun: false,
    });
    expect(resolveCutoverDryRunState({ cutover: true, dryRun: false }, { cutover: false }, true)).toEqual({
      cutover: false,
      dryRun: false,
    });
    expect(resolveCutoverDryRunState({ cutover: false, dryRun: false }, { cutover: true, dryRun: true }, false)).toEqual({
      cutover: false,
      dryRun: true,
    });
  });

  it('builds StartMigrationJobRequest with cutover mutex enforced', () => {
    expect(
      buildStartMigrationJobBody({
        sourceId: 'src-1',
        sourceDriver: 'nexus3',
        sourceRepoName: 'maven-releases',
        targetRepoId: 'repo-1',
        cutover: true,
        dryRun: true, // must be forced false when cutover=true
      }),
    ).toEqual({
      sourceId: 'src-1',
      sourceRepoName: 'maven-releases',
      targetRepoId: 'repo-1',
      cutover: true,
      dryRun: false,
    });

    expect(
      buildStartMigrationJobBody({
        sourceId: 'src-2',
        sourceDriver: 'arka',
        sourceRepoName: 'npm-hosted',
        targetRepoId: 'repo-2',
        cutover: true, // ignored for non-nexus3
        dryRun: true,
      }),
    ).toEqual({
      sourceId: 'src-2',
      sourceRepoName: 'npm-hosted',
      targetRepoId: 'repo-2',
      dryRun: true,
    });
  });

  it('identifies terminal migration job statuses', () => {
    expect(isMigrationJobTerminal('pending')).toBe(false);
    expect(isMigrationJobTerminal('running')).toBe(false);
    expect(isMigrationJobTerminal('completed')).toBe(true);
    expect(isMigrationJobTerminal('failed')).toBe(true);
    expect(isMigrationJobTerminal('canceled')).toBe(true);
  });
});

describe('m3Payloads — failed item retry & incremental sync', () => {
  it('requires at least one selected item ID for selected retry and deduplicates IDs', () => {
    expect(canRetrySelectedFailedItems([])).toBe(false);
    expect(canRetrySelectedFailedItems(['', '   '])).toBe(false);
    expect(canRetrySelectedFailedItems(['com/acme/a.jar'])).toBe(true);

    expect(buildRetrySelectedFailedBody('maven-releases', [])).toBeNull();
    expect(
      buildRetrySelectedFailedBody('maven-releases', [' com/acme/a.jar ', 'com/acme/b.jar', 'com/acme/a.jar']),
    ).toEqual({
      kind: 'asset',
      repository: 'maven-releases',
      itemIds: ['com/acme/a.jar', 'com/acme/b.jar'],
    });
  });

  it('builds bulk retry payload omitting itemIds', () => {
    const body = buildRetryAllFailedAssetsBody('maven-releases');
    expect(body).toEqual({ kind: 'asset', repository: 'maven-releases' });
    expect('itemIds' in body).toBe(false);
  });

  it('preserves exact saved job watermark or sends empty object for sync', () => {
    expect(buildSyncCutoverBody('2026-11-28T01:23:45Z')).toEqual({ since: '2026-11-28T01:23:45Z' });
    expect(buildSyncCutoverBody('  2026-11-28T01:23:45.123Z  ')).toEqual({ since: '2026-11-28T01:23:45.123Z' });
    expect(buildSyncCutoverBody(null)).toEqual({});
    expect(buildSyncCutoverBody(undefined)).toEqual({});
    expect(buildSyncCutoverBody('   ')).toEqual({});
  });

  it('builds arkactl cutover-check CLI command for single-repo and source-wide scopes', () => {
    expect(buildCutoverCheckCliCommand('job-uuid-1', false)).toBe(
      'arkactl migration cutover-check job-uuid-1 --json',
    );
    expect(buildCutoverCheckCliCommand('job-uuid-1', true)).toBe(
      'arkactl migration cutover-check job-uuid-1 --source-wide --json',
    );
  });
});

describe('m3Payloads — hosted directory delete gating & confirmation', () => {
  it('enforces all 4 entry gate conditions strictly', () => {
    const writableMavenHosted = {
      type: 'hosted' as const,
      format: 'maven',
      allowedActions: ['read', 'write'] as Array<'read' | 'write' | 'admin'>,
    };

    // All 4 conditions met
    expect(canShowDirectoryDeleteEntry({ publicMode: false, repo: writableMavenHosted, formats: SAMPLE_FORMATS })).toBe(
      true,
    );

    // 1. Public mode hides entry
    expect(canShowDirectoryDeleteEntry({ publicMode: true, repo: writableMavenHosted, formats: SAMPLE_FORMATS })).toBe(
      false,
    );

    // 2. Proxy and Group repos hide entry
    expect(
      canShowDirectoryDeleteEntry({
        publicMode: false,
        repo: { ...writableMavenHosted, type: 'proxy' },
        formats: SAMPLE_FORMATS,
      }),
    ).toBe(false);
    expect(
      canShowDirectoryDeleteEntry({
        publicMode: false,
        repo: { ...writableMavenHosted, type: 'group' },
        formats: SAMPLE_FORMATS,
      }),
    ).toBe(false);

    // 3. OCI & Git LFS (hostedDirectoryDelete=false) and unloaded formats hide entry
    expect(
      canShowDirectoryDeleteEntry({
        publicMode: false,
        repo: { ...writableMavenHosted, format: 'oci' },
        formats: SAMPLE_FORMATS,
      }),
    ).toBe(false);
    expect(
      canShowDirectoryDeleteEntry({
        publicMode: false,
        repo: { ...writableMavenHosted, format: 'gitlfs' },
        formats: SAMPLE_FORMATS,
      }),
    ).toBe(false);
    expect(canShowDirectoryDeleteEntry({ publicMode: false, repo: writableMavenHosted, formats: undefined })).toBe(
      false,
    );

    // 4. Missing write action (read-only user, DENY policy, or offline repo) hides entry
    expect(
      canShowDirectoryDeleteEntry({
        publicMode: false,
        repo: { ...writableMavenHosted, allowedActions: ['read'] },
        formats: SAMPLE_FORMATS,
      }),
    ).toBe(false);
    expect(
      canShowDirectoryDeleteEntry({
        publicMode: false,
        repo: { ...writableMavenHosted, allowedActions: null },
        formats: SAMPLE_FORMATS,
      }),
    ).toBe(false);
  });

  it('blocks confirmation when allowed=false or deniedCount>0 and checks exact prefix equality', () => {
    const allowedPreview = { allowed: true, deniedCount: 0, prefix: 'com/acme/legacy' };
    const cselBlocked = { allowed: false, deniedCount: 3, prefix: 'com/acme/legacy' };
    const denyEmptyBlocked = { allowed: false, deniedCount: 0, prefix: 'com/acme/empty' };
    const inconsistentDenied = { allowed: true, deniedCount: 1, prefix: 'com/acme/partial' };

    expect(isDirectoryDeletePreviewBlocked(allowedPreview)).toBe(false);
    expect(isDirectoryDeletePreviewBlocked(cselBlocked)).toBe(true);
    expect(isDirectoryDeletePreviewBlocked(denyEmptyBlocked)).toBe(true);
    expect(isDirectoryDeletePreviewBlocked(inconsistentDenied)).toBe(true);
    expect(isDirectoryDeletePreviewBlocked(null)).toBe(true);

    expect(canConfirmDirectoryDelete(allowedPreview, 'com/acme/legacy')).toBe(true);
    expect(canConfirmDirectoryDelete(allowedPreview, 'com/acme/legacy/')).toBe(false);
    expect(canConfirmDirectoryDelete(allowedPreview, ' com/acme/legacy')).toBe(false);
    expect(canConfirmDirectoryDelete(cselBlocked, 'com/acme/legacy')).toBe(false);
    expect(canConfirmDirectoryDelete(denyEmptyBlocked, 'com/acme/empty')).toBe(false);

    expect(buildDeleteDirectoryBody(allowedPreview, 'com/acme/legacy')).toEqual({
      prefix: 'com/acme/legacy',
      confirmPrefix: 'com/acme/legacy',
    });
    expect(buildDeleteDirectoryBody(allowedPreview, 'com/acme/other')).toBeNull();
    expect(buildDeleteDirectoryBody(cselBlocked, 'com/acme/legacy')).toBeNull();
  });

  it('binds a recoverable directory confirmation to the complete preview', () => {
    const preview = { prefix: 'pkg', allowed: true, deniedCount: 0, recoveryDays: 5, fingerprint: 'a'.repeat(64) };
    expect(buildDeleteDirectoryBody(preview, 'pkg')).toEqual({
      prefix: 'pkg', confirmPrefix: 'pkg', recoveryDays: 5, expectedFingerprint: preview.fingerprint,
    });
    expect(buildDeleteDirectoryBody({ ...preview, deniedCount: 1 }, 'pkg')).toBeNull();
  });

  it('checks deleted directory subtree containment without sibling collisions', () => {
    expect(isPathWithinDirectoryPrefix('com/acme/app/1.0/app-1.0.jar', 'com/acme/app')).toBe(true);
    expect(isPathWithinDirectoryPrefix('/com/acme/app/1.0/app-1.0.jar', '/com/acme/app/')).toBe(true);
    expect(isPathWithinDirectoryPrefix('com/acme/app', 'com/acme/app')).toBe(true);
    expect(isPathWithinDirectoryPrefix('com/acme/app2/1.0/app.jar', 'com/acme/app')).toBe(false);
    expect(isPathWithinDirectoryPrefix('', 'com/acme/app')).toBe(false);
  });
});

describe('m3Payloads — Nexus 3 compat gating & route keys', () => {
  it('gates Nexus 3 compat status strictly to platform admins (hides from delegated routing:manage members)', () => {
    expect(canViewNexus3Compat({ authenticated: true, role: 'admin' })).toBe(true);
    expect(canViewNexus3Compat({ authenticated: true, role: 'member' })).toBe(false);
    expect(canViewNexus3Compat({ authenticated: false, role: 'admin' })).toBe(false);
    expect(canViewNexus3Compat(null)).toBe(false);
  });

  it('produces unique row keys for routes sharing a path with different HTTP methods', () => {
    const routes = [
      { method: 'GET', path: '/service/rest/v1/status' },
      { method: 'GET', path: '/service/rest/v1/repositories' },
      { method: 'GET', path: '/service/rest/v1/components' },
      { method: 'GET', path: '/service/rest/v1/components/{id}' },
      { method: 'POST', path: '/service/rest/v1/components' },
      { method: 'DELETE', path: '/service/rest/v1/components/{id}' },
      { method: 'GET', path: '/service/rest/v1/assets' },
      { method: 'GET', path: '/service/rest/v1/assets/{id}' },
      { method: 'DELETE', path: '/service/rest/v1/assets/{id}' },
      { method: 'GET', path: '/service/rest/v1/search' },
      { method: 'GET', path: '/service/rest/v1/search/assets' },
      { method: 'GET', path: '/service/rest/v1/search/assets/download' },
    ];
    const keys = routes.map(getNexus3CompatRouteKey);
    expect(new Set(keys).size).toBe(12);
    expect(keys[2]).toBe('GET:/service/rest/v1/components');
    expect(keys[4]).toBe('POST:/service/rest/v1/components');
    expect(keys[3]).toBe('GET:/service/rest/v1/components/{id}');
    expect(keys[5]).toBe('DELETE:/service/rest/v1/components/{id}');
  });
});
