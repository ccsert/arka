import { describe, expect, it } from 'vitest';
import {
  buildCreateGcsPoolBody,
  buildCreateWorkloadOidcBody,
  buildPromoteBuildBody,
  buildUpdateGcsPoolBody,
  buildWorkloadExchangeSnippet,
  formatPropertyFilter,
  hasConcreteWorkloadIdentityConstraint,
  isMigrationDriverValue,
  isValidPropertyKey,
  migrationDriverPlaceholder,
  parsePropertyFilter,
  resolveGcsAuthMode,
  validateGcsPoolForm,
} from './v11Payloads';

describe('v11Payloads property helpers', () => {
  it('validates property keys and parses key=value filters', () => {
    expect(isValidPropertyKey('qa.status')).toBe(true);
    expect(isValidPropertyKey('release_train-2026')).toBe(true);
    expect(isValidPropertyKey('')).toBe(false);
    expect(isValidPropertyKey('bad key')).toBe(false);

    expect(parsePropertyFilter('qa.status=approved')).toEqual({
      key: 'qa.status',
      value: 'approved',
    });
    expect(parsePropertyFilter('expr=a=b=c')).toEqual({
      key: 'expr',
      value: 'a=b=c',
    });
    expect(parsePropertyFilter('bare')).toBeNull();
    expect(parsePropertyFilter('=value')).toBeNull();
    expect(formatPropertyFilter({ key: 'env', value: 'prod' })).toBe('env=prod');
  });
});

describe('v11Payloads migration driver helpers', () => {
  it('accepts all four supported migration drivers', () => {
    expect(isMigrationDriverValue('nexus3')).toBe(true);
    expect(isMigrationDriverValue('arka')).toBe(true);
    expect(isMigrationDriverValue('artifactory')).toBe(true);
    expect(isMigrationDriverValue('harbor')).toBe(true);
    expect(isMigrationDriverValue('unknown')).toBe(false);
    expect(migrationDriverPlaceholder('artifactory')).toContain('/artifactory');
    expect(migrationDriverPlaceholder('harbor')).toContain('harbor');
  });
});

describe('v11Payloads GCS storage pool helpers', () => {
  it('resolves auth modes and validates bucket and service account JSON', () => {
    expect(resolveGcsAuthMode(undefined)).toBe('adc');
    expect(resolveGcsAuthMode({ authMode: 'service_account_json' })).toBe('service_account_json');
    expect(resolveGcsAuthMode({ authMode: 'anonymous' })).toBe('anonymous');

    expect(
      validateGcsPoolForm({
        isEdit: false,
        initialMode: 'adc',
        hasServiceAccountJson: false,
        bucket: 'INVALID_BUCKET',
        authMode: 'adc',
        serviceAccountJson: '',
      }),
    ).toBe('invalid_bucket');

    expect(
      validateGcsPoolForm({
        isEdit: false,
        initialMode: 'adc',
        hasServiceAccountJson: false,
        bucket: 'arka-prod-blobs',
        authMode: 'service_account_json',
        serviceAccountJson: '',
      }),
    ).toBe('missing_sa_json');

    expect(
      validateGcsPoolForm({
        isEdit: true,
        initialMode: 'service_account_json',
        hasServiceAccountJson: true,
        bucket: 'arka-prod-blobs',
        authMode: 'service_account_json',
        serviceAccountJson: '',
      }),
    ).toBeNull();
  });

  it('builds create and update bodies while preserving secrets on edit', () => {
    const createBody = buildCreateGcsPoolBody({
      name: 'gcs-primary',
      isDefault: true,
      bucket: 'arka-blobs',
      prefix: 'prod',
      endpoint: '',
      publicEndpoint: 'https://storage.googleapis.com',
      authMode: 'service_account_json',
      serviceAccountJson: '{"type":"service_account"}',
    });
    expect(createBody.driver).toBe('gcs');
    expect(createBody.serviceAccountJson).toBe('{"type":"service_account"}');
    expect(createBody.publicEndpoint).toBe('https://storage.googleapis.com');

    const updateBody = buildUpdateGcsPoolBody(
      { config: { authMode: 'service_account_json', hasAccessKey: false, hasSecretKey: false } },
      {
        name: 'gcs-primary',
        isDefault: false,
        bucket: 'arka-blobs',
        prefix: 'prod',
        endpoint: '',
        publicEndpoint: '',
        authMode: 'service_account_json',
        serviceAccountJson: '',
      },
    );
    expect(updateBody.authMode).toBeUndefined();
    expect(updateBody.serviceAccountJson).toBeUndefined();
  });
});

describe('v11Payloads Workload OIDC helpers', () => {
  it('enforces non-wildcard, non-envelope identity constraints', () => {
    expect(hasConcreteWorkloadIdentityConstraint('', [])).toBe(false);
    expect(hasConcreteWorkloadIdentityConstraint('***', [])).toBe(false);
    expect(
      hasConcreteWorkloadIdentityConstraint('', [
        { key: 'iss', value: 'https://token.actions.githubusercontent.com' },
        { key: '/aud', value: 'arka' },
      ]),
    ).toBe(false);
    expect(hasConcreteWorkloadIdentityConstraint('repo:ccsert/arka:*', [])).toBe(true);
    expect(
      hasConcreteWorkloadIdentityConstraint('', [{ key: 'repository', value: 'ccsert/arka' }]),
    ).toBe(true);
  });

  it('clamps maxTtlSeconds and builds copyable CLI snippet', () => {
    const body = buildCreateWorkloadOidcBody({
      name: 'gh-main',
      issuerUrl: 'https://token.actions.githubusercontent.com',
      audience: 'arka',
      jwksUrl: '',
      subjectPattern: 'repo:ccsert/arka:ref:refs/heads/main',
      claims: [{ key: 'repository', value: 'ccsert/arka' }],
      principalUserId: 'user-1',
      scopes: ['read', 'write'],
      maxTtlSeconds: 99999,
      enabled: true,
    });
    expect(body.maxTtlSeconds).toBe(3600);
    expect(body.claimMatches).toEqual({ repository: 'ccsert/arka' });
    expect(buildWorkloadExchangeSnippet('gh-main', 'https://arka.example.org/')).toContain(
      '--provider gh-main',
    );
  });
});

describe('v11Payloads Build Promotion helpers', () => {
  it('filters invalid property entries and builds promotion payload', () => {
    const body = buildPromoteBuildBody({
      sourceRepositoryId: 'repo-dev',
      targetRepositoryId: 'repo-prod',
      comment: 'QA approved',
      copyProperties: true,
      enforcePolicyGate: true,
      dryRun: true,
      properties: [
        { key: 'stage', value: 'prod' },
        { key: 'bad key!', value: 'ignored' },
      ],
    });
    expect(body.properties).toEqual([{ key: 'stage', value: 'prod' }]);
    expect(body.dryRun).toBe(true);
  });
});
