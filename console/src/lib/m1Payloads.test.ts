import { describe, expect, it } from 'vitest';
import {
  buildCreateRepositoryWritePolicy,
  buildCreateStoragePoolBody,
  buildUpdateRepositoryWritePolicy,
  buildUpdateStoragePoolBody,
  buildUpdateUpstreamPayload,
  buildUpsertOidcBody,
  getWritePolicyChangeRisk,
  needsSwitchToAwsDefaultConfirm,
  resolvePoolAuthMode,
  validateS3PoolCredentials,
  willClearOidcSecretOnSave,
  type StoragePoolFormValues,
} from './m1Payloads';

const basePoolForm: StoragePoolFormValues = {
  name: 's3-prod',
  driver: 's3',
  isDefault: false,
  rootDir: '',
  endpoint: 'https://s3.us-east-1.amazonaws.com',
  publicEndpoint: '',
  region: 'us-east-1',
  bucket: 'arka-prod',
  authMode: 'static',
  accessKey: 'AKIAEXAMPLE',
  secretKey: 'super-secret',
  pathStyle: false,
  autoCreateBucket: true,
};

describe('writePolicy helpers', () => {
  it('omits writePolicy on create for non-hosted repos and default allow', () => {
    expect(buildCreateRepositoryWritePolicy('proxy', 'deny')).toBeUndefined();
    expect(buildCreateRepositoryWritePolicy('group', 'allow_once')).toBeUndefined();
    expect(buildCreateRepositoryWritePolicy('hosted', 'allow')).toBeUndefined();
    expect(buildCreateRepositoryWritePolicy('hosted', 'allow_once')).toBe('allow_once');
    expect(buildCreateRepositoryWritePolicy('hosted', 'deny')).toBe('deny');
  });

  it('omits writePolicy on PATCH when unchanged, and explicitly sends allow when resetting', () => {
    expect(buildUpdateRepositoryWritePolicy('hosted', 'allow_once', 'allow_once')).toBeUndefined();
    expect(buildUpdateRepositoryWritePolicy('hosted', 'allow_once', 'allow')).toBe('allow');
    expect(buildUpdateRepositoryWritePolicy('hosted', 'deny', 'allow')).toBe('allow');
    expect(buildUpdateRepositoryWritePolicy('hosted', 'allow', 'deny')).toBe('deny');
    expect(buildUpdateRepositoryWritePolicy('proxy', 'allow', 'deny')).toBeUndefined();
  });

  it('flags risky writePolicy transitions requiring ConfirmDialog', () => {
    expect(getWritePolicyChangeRisk('allow', 'deny')).toBe('block_writes');
    expect(getWritePolicyChangeRisk('allow_once', 'deny')).toBe('block_writes');
    expect(getWritePolicyChangeRisk('allow_once', 'allow')).toBe('relax_immutable');
    expect(getWritePolicyChangeRisk('allow', 'allow_once')).toBeNull();
    expect(getWritePolicyChangeRisk('deny', 'allow_once')).toBeNull();
    expect(getWritePolicyChangeRisk('allow', 'allow')).toBeNull();
  });
});

describe('S3 storage pool authMode & credentials', () => {
  it('defaults legacy S3 pools without authMode to static', () => {
    expect(resolvePoolAuthMode(undefined)).toBe('static');
    expect(resolvePoolAuthMode({})).toBe('static');
    expect(resolvePoolAuthMode({ authMode: 'static' })).toBe('static');
    expect(resolvePoolAuthMode({ authMode: 'aws_default' })).toBe('aws_default');
  });

  it('omits static keys when creating an aws_default pool', () => {
    const body = buildCreateStoragePoolBody({
      ...basePoolForm,
      authMode: 'aws_default',
      accessKey: 'SHOULD-NOT-SEND',
      secretKey: 'SHOULD-NOT-SEND',
    });
    expect(body.authMode).toBe('aws_default');
    expect('accessKey' in body).toBe(false);
    expect('secretKey' in body).toBe(false);
  });

  it('omits authMode and blank static keys on PATCH when mode is unchanged', () => {
    const initial = {
      driver: 's3',
      config: { authMode: 'static' as const, hasAccessKey: true, hasSecretKey: true },
    };
    const body = buildUpdateStoragePoolBody(initial, {
      ...basePoolForm,
      authMode: 'static',
      accessKey: '',
      secretKey: '',
    });
    expect('authMode' in body).toBe(false);
    expect('accessKey' in body).toBe(false);
    expect('secretKey' in body).toBe(false);
  });

  it('sends top-level authMode=aws_default and omits keys when switching static -> aws_default', () => {
    const initial = {
      driver: 's3',
      config: { authMode: 'static' as const, hasAccessKey: true, hasSecretKey: true },
    };
    expect(needsSwitchToAwsDefaultConfirm(true, initial, 'aws_default')).toBe(true);
    expect(needsSwitchToAwsDefaultConfirm(true, initial, 'static')).toBe(false);

    const body = buildUpdateStoragePoolBody(initial, {
      ...basePoolForm,
      authMode: 'aws_default',
      accessKey: 'stale-key',
      secretKey: 'stale-secret',
    });
    expect(body.authMode).toBe('aws_default');
    expect('accessKey' in body).toBe(false);
    expect('secretKey' in body).toBe(false);
  });

  it('requires full key pair when creating static pool or switching aws_default -> static', () => {
    expect(
      validateS3PoolCredentials({
        isEdit: false,
        initialMode: 'static',
        authMode: 'static',
        accessKey: 'AKIA',
        secretKey: '',
      }),
    ).toBe('missing_static_credentials');

    expect(
      validateS3PoolCredentials({
        isEdit: true,
        initialMode: 'aws_default',
        authMode: 'static',
        accessKey: '',
        secretKey: '',
      }),
    ).toBe('missing_static_credentials');

    expect(
      validateS3PoolCredentials({
        isEdit: true,
        initialMode: 'aws_default',
        authMode: 'static',
        accessKey: 'AKIA123',
        secretKey: 'SEC456',
      }),
    ).toBeNull();

    expect(
      validateS3PoolCredentials({
        isEdit: true,
        initialMode: 'static',
        authMode: 'static',
        accessKey: '',
        secretKey: '',
      }),
    ).toBeNull();
  });

  it('never sends authMode on filesystem pools', () => {
    const body = buildCreateStoragePoolBody({
      ...basePoolForm,
      driver: 'fs',
      rootDir: '/data/blobs',
    });
    expect(body).toEqual({
      name: 's3-prod',
      driver: 'fs',
      isDefault: false,
      rootDir: '/data/blobs',
    });
    expect('authMode' in body).toBe(false);
  });
});

describe('OIDC secret clearing guard', () => {
  const okta = { id: '1', name: 'corp-okta', hasClientSecret: true };
  const publicPkce = { id: '2', name: 'public-pkce', hasClientSecret: false };
  const providers = [okta, publicPkce];

  it('warns when saving an existing OIDC provider with secret and empty input', () => {
    expect(willClearOidcSecretOnSave(okta, 'corp-okta', providers, '')).toBe(true);
    expect(willClearOidcSecretOnSave(null, 'corp-okta', providers, '')).toBe(true);
  });

  it('does not warn when secret is re-entered or provider had no secret', () => {
    expect(willClearOidcSecretOnSave(okta, 'corp-okta', providers, 'new-secret')).toBe(false);
    expect(willClearOidcSecretOnSave(publicPkce, 'public-pkce', providers, '')).toBe(false);
    expect(willClearOidcSecretOnSave(null, 'brand-new', providers, '')).toBe(false);
  });

  it('omits clientSecret when empty and includes it when provided', () => {
    const withoutSecret = buildUpsertOidcBody({
      name: 'corp-okta',
      issuerUrl: 'https://idp.example.com',
      clientId: 'arka',
      clientSecret: '',
      redirectUrl: 'https://arka.example.com/auth/oidc/callback',
      defaultRole: 'member',
      enabled: true,
    });
    expect('clientSecret' in withoutSecret).toBe(false);

    const withSecret = buildUpsertOidcBody({
      name: 'corp-okta',
      issuerUrl: 'https://idp.example.com',
      clientId: 'arka',
      clientSecret: 's3cr3t',
      redirectUrl: 'https://arka.example.com/auth/oidc/callback',
      defaultRole: 'member',
      enabled: true,
    });
    expect(withSecret.clientSecret).toBe('s3cr3t');
  });
});

describe('Repository upstream credential payload', () => {
  it('omits blank passwords/tokens and handles clearProxyAuth cleanly', () => {
    const keep = buildUpdateUpstreamPayload(
      { proxyUrl: 'http://proxy.corp:8080' },
      {
        url: 'https://repo1.maven.org/maven2',
        username: 'svc-reader',
        password: '',
        bearerToken: '',
        proxyUrl: 'http://proxy.corp:8080',
        proxyUsername: 'puser',
        proxyPassword: '',
        clearProxyAuth: false,
        cacheTtlSeconds: 3600,
        metadataCacheTtlSeconds: 300,
        negativeCacheTtlSeconds: 60,
        pullThroughPersist: true,
      },
    );
    expect('password' in keep).toBe(false);
    expect('bearerToken' in keep).toBe(false);
    expect('proxyPassword' in keep).toBe(false);
    expect('clearProxyAuth' in keep).toBe(false);

    const cleared = buildUpdateUpstreamPayload(
      { proxyUrl: 'http://proxy.corp:8080' },
      {
        url: 'https://repo1.maven.org/maven2',
        username: '',
        password: '',
        bearerToken: '',
        proxyUrl: 'http://proxy.corp:8080',
        proxyUsername: 'puser',
        proxyPassword: 'ignored',
        clearProxyAuth: true,
        cacheTtlSeconds: 3600,
        metadataCacheTtlSeconds: 300,
        negativeCacheTtlSeconds: 60,
        pullThroughPersist: true,
      },
    );
    expect(cleared.clearProxyAuth).toBe(true);
    expect('proxyUsername' in cleared).toBe(false);
    expect('proxyPassword' in cleared).toBe(false);
  });
});
