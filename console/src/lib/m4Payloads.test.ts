import { describe, expect, it } from 'vitest';
import { ApiError } from './api';
import {
  buildAptFormatConfig,
  buildAssetSbomQueryKey,
  buildCreateStoragePoolM4Body,
  buildGenerateSigningKeyBody,
  buildOhpmFormatConfig,
  buildRpmFormatConfig,
  buildStreamingDownloadPatch,
  buildUpdateStoragePoolM4Body,
  buildUpsertSecurityPolicyBody,
  canManageSigningKeys,
  canViewScannerStatus,
  computeAptAutoValiditySeconds,
  computeScannerDiskAllocatedBytes,
  computeUtilizationPct,
  hasSemanticRetentionSummary,
  isAssetSbomNotFoundError,
  MAX_IGNORED_VULN_IDS,
  needsAzureAuthModeSwitchNotice,
  normalizeIgnoredVulnerabilityIds,
  pickSbomDocument,
  resolveAssetSbomRepositoryId,
  resolveAzureAuthMode,
  resolveFsAccelHeaderChange,
  resolveRetentionVersionGrouping,
  resolveScannerModeOption,
  resolveScannerStatusState,
  validateAptFormatConfig,
  validateAzureStoragePool,
  validateFsAccelConfig,
  validateGenerateSigningKey,
  validateOhpmPublishKeys,
  validateRpmFormatConfig,
  validateVulnerabilityId,
  type StoragePoolFormValuesM4,
} from './m4Payloads';

const basePoolM4: StoragePoolFormValuesM4 = {
  name: 'azure-prod',
  driver: 'azure_blob',
  isDefault: false,
  rootDir: '/data/blobs',
  endpoint: '',
  publicEndpoint: '',
  region: 'us-east-1',
  bucket: '',
  authMode: 'static',
  accessKey: '',
  secretKey: '',
  pathStyle: true,
  autoCreateBucket: true,
  fsAccelEnabled: false,
  fsAccelHeader: 'X-Accel-Redirect',
  fsAccelPrefix: '',
  accountName: 'arkaprodstore01',
  container: 'arka-blobs',
  azureEndpoint: '',
  azurePrefix: 'prod/v1/',
  azureAuthMode: 'shared_key',
  accountKey: 'dGVzdC1zaGFyZWQta2V5',
  sasToken: '',
};

describe('m4Payloads — platform admin gating & scanner status', () => {
  it('gates scanner status and signing key management strictly to platform admins', () => {
    const admin = { authenticated: true, role: 'admin' };
    const delegatedMember = { authenticated: true, role: 'member' };
    const unauthAdmin = { authenticated: false, role: 'admin' };

    expect(canViewScannerStatus(admin)).toBe(true);
    expect(canViewScannerStatus(delegatedMember)).toBe(false);
    expect(canViewScannerStatus(unauthAdmin)).toBe(false);
    expect(canViewScannerStatus(null)).toBe(false);

    expect(canManageSigningKeys(admin)).toBe(true);
    expect(canManageSigningKeys(delegatedMember)).toBe(false);
    expect(canManageSigningKeys(undefined)).toBe(false);
  });

  it('classifies all 4 Scanner Sidecar states and computes backpressure telemetry', () => {
    expect(resolveScannerStatusState(null)).toBe('unconfigured');
    expect(
      resolveScannerStatusState({ configured: false, connected: false, dbReady: false, ready: false }),
    ).toBe('unconfigured');
    expect(
      resolveScannerStatusState({ configured: true, connected: false, dbReady: false, ready: false }),
    ).toBe('disconnected');
    expect(
      resolveScannerStatusState({ configured: true, connected: true, dbReady: false, ready: false }),
    ).toBe('db_not_ready');
    expect(
      resolveScannerStatusState({ configured: true, connected: true, dbReady: true, ready: true }),
    ).toBe('ready');

    expect(computeUtilizationPct(3, 4)).toBe(75);
    expect(computeUtilizationPct(10, 0)).toBe(0);
    expect(computeScannerDiskAllocatedBytes({ diskUsedBytes: 1000, diskReservedBytes: 500 })).toBe(1500);
  });

  it('enforces target repository requirement for staged signing keys', () => {
    expect(validateGenerateSigningKey({ name: '', repoId: 'repo-1', staged: false })).toBe('missing_name');
    expect(validateGenerateSigningKey({ name: 'apt-key-2026', repoId: '__platform__', staged: true })).toBe(
      'staged_requires_repo',
    );
    expect(validateGenerateSigningKey({ name: 'apt-key-2026', repoId: 'repo-apt-1', staged: true })).toBeNull();

    expect(
      buildGenerateSigningKeyBody({
        name: ' apt-key-2026 ',
        algorithm: 'rsa-4096',
        repoId: 'repo-apt-1',
        staged: true,
      }),
    ).toEqual({
      name: 'apt-key-2026',
      algorithm: 'rsa-4096',
      repoId: 'repo-apt-1',
      staged: true,
    });

    const platformBody = buildGenerateSigningKeyBody({
      name: 'platform-key',
      algorithm: 'rsa-2048',
      repoId: '__platform__',
      staged: false,
    });
    expect(platformBody).toEqual({ name: 'platform-key', algorithm: 'rsa-2048' });
    expect('repoId' in platformBody).toBe(false);
    expect('staged' in platformBody).toBe(false);
  });
});

describe('m4Payloads — security policy sidecar, group reuse, ignored CVEs & SBOM', () => {
  it('maps Sidecar vs Local Grype cleanly and explicitly sends scannerExecution: local on revert', () => {
    expect(resolveScannerModeOption({ scannerDriver: 'grype', scannerExecution: 'sidecar' })).toBe('grype_sidecar');
    expect(resolveScannerModeOption({ scannerDriver: 'grype', scannerExecution: 'local' })).toBe('grype_local');
    expect(resolveScannerModeOption({ scannerDriver: 'trivy', scannerExecution: 'local' })).toBe('trivy');
    expect(resolveScannerModeOption({ scannerDriver: 'builtin', scannerExecution: 'local' })).toBe('builtin');

    const sidecarBody = buildUpsertSecurityPolicyBody({
      repoType: 'hosted',
      scannerMode: 'grype_sidecar',
      blockSeverity: 'high',
      scanOnPublish: true,
      groupScanReuse: true, // must be omitted for hosted!
      quarantineEnabled: true,
      blockUnscanned: true,
      requireSignature: false,
      ignoredVulnerabilityIds: [' cve-2026-0001 ', 'GHSA-aaaa-bbbb-cccc', 'CVE-2026-0001'],
    });
    expect(sidecarBody).toEqual({
      scannerDriver: 'grype',
      scannerExecution: 'sidecar',
      blockSeverity: 'high',
      scanOnPublish: true,
      quarantineEnabled: true,
      blockUnscanned: true,
      requireSignature: false,
      ignoredVulnerabilityIds: ['CVE-2026-0001', 'GHSA-AAAA-BBBB-CCCC'],
    });
    expect('groupScanReuse' in sidecarBody).toBe(false);

    const localBody = buildUpsertSecurityPolicyBody({
      repoType: 'group',
      scannerMode: 'grype_local',
      blockSeverity: 'critical',
      scanOnPublish: true, // must be omitted for group!
      groupScanReuse: true,
      quarantineEnabled: true,
      blockUnscanned: false,
      requireSignature: false,
      ignoredVulnerabilityIds: [],
    });
    expect(localBody).toEqual({
      scannerDriver: 'grype',
      scannerExecution: 'local',
      blockSeverity: 'critical',
      groupScanReuse: true,
      quarantineEnabled: true,
      blockUnscanned: false,
      requireSignature: false,
      ignoredVulnerabilityIds: [],
    });
    expect('scanOnPublish' in localBody).toBe(false);
  });

  it('validates, deduplicates, uppercases, caps at 200, and clears ignoredVulnerabilityIds', () => {
    expect(validateVulnerabilityId('')).toBe('empty');
    expect(validateVulnerabilityId('bad id with spaces')).toBe('invalid_format');
    expect(validateVulnerabilityId('cve-2026-12345')).toBeNull();
    expect(validateVulnerabilityId('GHSA-1234-abcd-5678')).toBeNull();

    const many = Array.from({ length: 220 }, (_, i) => `CVE-2026-${String(i).padStart(4, '0')}`);
    const normalized = normalizeIgnoredVulnerabilityIds(many);
    expect(normalized.length).toBe(MAX_IGNORED_VULN_IDS);
    expect(normalizeIgnoredVulnerabilityIds([])).toEqual([]);
  });

  it('builds isolated SBOM query keys and detects restricted 404 safely', () => {
    expect(resolveAssetSbomRepositoryId({ id: 'grp-1', type: 'group' })).toBe('grp-1');
    expect(resolveAssetSbomRepositoryId({ id: 'host-1', type: 'hosted' })).toBeUndefined();
    expect(buildAssetSbomQueryKey('asset-1', 'grp-1', 'cyclonedx')).toEqual([
      'asset',
      'asset-1',
      'sbom',
      'grp-1',
      'cyclonedx',
    ]);
    expect(buildAssetSbomQueryKey('asset-1', undefined, 'spdx')).toEqual([
      'asset',
      'asset-1',
      'sbom',
      '',
      'spdx',
    ]);

    expect(isAssetSbomNotFoundError(new ApiError(404, 'not_found', 'Not Found'))).toBe(true);
    expect(isAssetSbomNotFoundError(new ApiError(500, 'internal', 'Boom'))).toBe(false);
    expect(pickSbomDocument(null, 'cyclonedx')).toBeNull();
  });
});

describe('m4Payloads — semantic retention & proxy streaming download PATCH', () => {
  it('resolves versionGrouping from policy or falls back by repo format', () => {
    expect(resolveRetentionVersionGrouping({ versionGrouping: 'maven_snapshot_build' }, 'raw')).toBe(
      'maven_snapshot_build',
    );
    expect(resolveRetentionVersionGrouping({ versionGrouping: 'oci_manifest_digest' }, 'oci')).toBe(
      'oci_manifest_digest',
    );
    expect(resolveRetentionVersionGrouping({ versionGrouping: 'asset' }, 'npm')).toBe('asset');
    expect(resolveRetentionVersionGrouping(null, 'maven')).toBe('maven_snapshot_build');
    expect(resolveRetentionVersionGrouping(null, 'oci')).toBe('oci_manifest_digest');
    expect(resolveRetentionVersionGrouping(undefined, 'npm')).toBe('asset');

    expect(hasSemanticRetentionSummary({ semantic: undefined })).toBe(false);
    expect(
      hasSemanticRetentionSummary({
        semantic: {
          grouping: 'oci_manifest_digest',
          retainedGroups: 5,
          deletedGroups: 2,
          protectedSharedLayers: 7,
        },
      }),
    ).toBe(true);
  });

  it('constructs minimal single-field dirty PATCH for streamingDownloadEnabled', () => {
    expect(buildStreamingDownloadPatch(false, false)).toBeNull();
    expect(buildStreamingDownloadPatch(false, true)).toEqual({
      upstream: { streamingDownloadEnabled: true },
    });
    expect(buildStreamingDownloadPatch(true, false)).toEqual({
      upstream: { streamingDownloadEnabled: false },
    });
  });
});

describe('m4Payloads — Azure Blob storage pool & local FS reverse-proxy offload', () => {
  it('validates Azure Blob auth mode credentials on create and mode switch', () => {
    expect(resolveAzureAuthMode(undefined)).toBe('shared_key');
    expect(resolveAzureAuthMode({ authMode: 'sas' })).toBe('sas');
    expect(resolveAzureAuthMode({ authMode: 'default_credential' })).toBe('default_credential');

    // Create shared_key requires accountKey
    expect(
      validateAzureStoragePool({
        isEdit: false,
        initialMode: 'shared_key',
        hasAccountKey: false,
        hasSasToken: false,
        accountName: 'arkaprod01',
        container: 'arka-blobs',
        prefix: '',
        authMode: 'shared_key',
        accountKey: '',
        sasToken: '',
      }),
    ).toBe('missing_account_key');

    // Edit switching shared_key -> sas requires sasToken
    expect(
      validateAzureStoragePool({
        isEdit: true,
        initialMode: 'shared_key',
        hasAccountKey: true,
        hasSasToken: false,
        accountName: 'arkaprod01',
        container: 'arka-blobs',
        prefix: 'team-a/blobs',
        authMode: 'sas',
        accountKey: '',
        sasToken: '',
      }),
    ).toBe('missing_sas_token');

    // Edit staying on sas with existing token allows blank sasToken
    expect(
      validateAzureStoragePool({
        isEdit: true,
        initialMode: 'sas',
        hasAccountKey: false,
        hasSasToken: true,
        accountName: 'arkaprod01',
        container: 'arka-blobs',
        prefix: 'team-a/',
        authMode: 'sas',
        accountKey: '',
        sasToken: '',
      }),
    ).toBeNull();

    // Switching to default_credential requires no secrets
    expect(
      validateAzureStoragePool({
        isEdit: true,
        initialMode: 'shared_key',
        hasAccountKey: true,
        hasSasToken: false,
        accountName: 'arkaprod01',
        container: 'arka-blobs',
        prefix: '',
        authMode: 'default_credential',
        accountKey: '',
        sasToken: '',
      }),
    ).toBeNull();

    const initialAzure = {
      driver: 'azure_blob',
      config: { authMode: 'shared_key' as const, hasAccessKey: false, hasSecretKey: false, hasAccountKey: true },
    };
    expect(needsAzureAuthModeSwitchNotice(true, initialAzure, 'sas')).toBe(true);
    expect(needsAzureAuthModeSwitchNotice(true, initialAzure, 'shared_key')).toBe(false);

    const switchPatch = buildUpdateStoragePoolM4Body(initialAzure, {
      ...basePoolM4,
      azureAuthMode: 'sas',
      accountKey: 'should-not-send',
      sasToken: 'sv=2024-01-01&sig=abc',
    });
    expect(switchPatch.authMode).toBe('sas');
    expect(switchPatch.sasToken).toBe('sv=2024-01-01&sig=abc');
    expect('accountKey' in switchPatch).toBe(false);
  });

  it('validates FS reverse-proxy X-Accel-Redirect prefix and clears prefix when switching to X-Sendfile', () => {
    expect(
      validateFsAccelConfig({ fsAccelEnabled: true, fsAccelHeader: 'X-Accel-Redirect', fsAccelPrefix: '' }),
    ).toBe('missing_prefix');
    expect(
      validateFsAccelConfig({ fsAccelEnabled: true, fsAccelHeader: 'X-Accel-Redirect', fsAccelPrefix: 'relative/path' }),
    ).toBe('invalid_prefix');
    expect(
      validateFsAccelConfig({ fsAccelEnabled: true, fsAccelHeader: 'X-Accel-Redirect', fsAccelPrefix: '/internal-blobs' }),
    ).toBeNull();
    expect(
      validateFsAccelConfig({ fsAccelEnabled: true, fsAccelHeader: 'X-Sendfile', fsAccelPrefix: '' }),
    ).toBeNull();

    expect(resolveFsAccelHeaderChange('X-Sendfile', '/internal-blobs')).toEqual({
      fsAccelHeader: 'X-Sendfile',
      fsAccelPrefix: '',
    });

    const createFs = buildCreateStoragePoolM4Body({
      ...basePoolM4,
      name: 'local-nvme',
      driver: 'fs',
      rootDir: '/var/lib/arka/blobs',
      fsAccelEnabled: true,
      fsAccelHeader: 'X-Accel-Redirect',
      fsAccelPrefix: '/internal-blobs',
    });
    expect(createFs).toEqual({
      name: 'local-nvme',
      driver: 'fs',
      isDefault: false,
      rootDir: '/var/lib/arka/blobs',
      fsAccelEnabled: true,
      fsAccelHeader: 'X-Accel-Redirect',
      fsAccelPrefix: '/internal-blobs',
    });

    const updateSendfile = buildUpdateStoragePoolM4Body(
      {
        driver: 'fs',
        config: {
          hasAccessKey: false,
          hasSecretKey: false,
          fsAccelEnabled: true,
          fsAccelHeader: 'X-Accel-Redirect',
          fsAccelPrefix: '/internal-blobs',
        },
      },
      {
        ...basePoolM4,
        name: 'local-nvme',
        driver: 'fs',
        rootDir: '/var/lib/arka/blobs',
        fsAccelEnabled: true,
        fsAccelHeader: 'X-Sendfile',
        fsAccelPrefix: '/stale-prefix',
      },
    );
    expect(updateSendfile.fsAccelHeader).toBe('X-Sendfile');
    expect(updateSendfile.fsAccelPrefix).toBe('');
  });
});

describe('m4Payloads — RPM / APT / OHPM repository formatConfig', () => {
  it('preserves explicit repodataDepth 0 and validates range 0..5 for RPM', () => {
    expect(validateRpmFormatConfig(0)).toBeNull();
    expect(validateRpmFormatConfig(2)).toBeNull();
    expect(validateRpmFormatConfig(5)).toBeNull();
    expect(validateRpmFormatConfig(-1)).toBe('invalid_depth');
    expect(validateRpmFormatConfig(6)).toBe('invalid_depth');

    const zeroCfg = buildRpmFormatConfig(0);
    expect(zeroCfg).toEqual({ repodataDepth: 0 });
    expect(zeroCfg.repodataDepth).toBe(0);
  });

  it('cross-validates APT signature refresh & validity seconds (validity > refresh)', () => {
    expect(computeAptAutoValiditySeconds(0)).toBe(0);
    expect(computeAptAutoValiditySeconds(3600)).toBe(86400);
    expect(computeAptAutoValiditySeconds(43200)).toBe(129600);
    expect(computeAptAutoValiditySeconds(86400)).toBe(259200);

    expect(validateAptFormatConfig({ aptSignatureRefreshSeconds: 0, aptSignatureValiditySeconds: 0 })).toBeNull();
    expect(validateAptFormatConfig({ aptSignatureRefreshSeconds: 30, aptSignatureValiditySeconds: 0 })).toBe(
      'refresh_out_of_range',
    );
    expect(validateAptFormatConfig({ aptSignatureRefreshSeconds: 0, aptSignatureValiditySeconds: 86400 })).toBe(
      'validity_requires_refresh',
    );
    expect(validateAptFormatConfig({ aptSignatureRefreshSeconds: 43200, aptSignatureValiditySeconds: 43200 })).toBe(
      'validity_must_exceed_refresh',
    );
    expect(validateAptFormatConfig({ aptSignatureRefreshSeconds: 43200, aptSignatureValiditySeconds: 86400 })).toBeNull();
    expect(
      validateAptFormatConfig({ aptSignatureRefreshSeconds: 43200, aptSignatureValiditySeconds: 2592001 }),
    ).toBe('validity_out_of_range');

    expect(buildAptFormatConfig({ aptSignatureRefreshSeconds: 43200, aptSignatureValiditySeconds: 0 })).toEqual({
      aptSignatureRefreshSeconds: 43200,
      aptSignatureValiditySeconds: 0,
    });
  });

  it('validates OHPM publish keys and supports explicit empty array [] to clear bindings', () => {
    expect(validateOhpmPublishKeys([])).toBeNull();
    expect(buildOhpmFormatConfig([])).toEqual({ ohpmPublishKeys: [] });

    const validKey = {
      publishId: 'ci-harmony-01',
      userId: '11111111-1111-1111-1111-111111111111',
      publicKey: '-----BEGIN PUBLIC KEY-----\nMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A\n-----END PUBLIC KEY-----',
    };
    expect(validateOhpmPublishKeys([validKey])).toBeNull();
    expect(validateOhpmPublishKeys([validKey, { ...validKey }])).toBe('duplicate_publish_id');
    expect(validateOhpmPublishKeys([{ ...validKey, publishId: 'bad id!' }])).toBe('invalid_publish_id');
    expect(validateOhpmPublishKeys([{ ...validKey, userId: '' }])).toBe('missing_user_id');
    expect(validateOhpmPublishKeys([{ ...validKey, publicKey: '' }])).toBe('missing_public_key');
  });
});
