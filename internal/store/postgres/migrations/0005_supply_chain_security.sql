ALTER TABLE async_jobs DROP CONSTRAINT IF EXISTS async_jobs_kind_check;
ALTER TABLE async_jobs ADD CONSTRAINT async_jobs_kind_check
    CHECK (kind IN ('blob_gc', 'retention_run', 'metadata_reindex', 'webhook_delivery', 'migration_sync', 'vulnerability_scan'));

CREATE TABLE IF NOT EXISTS security_policies (
    id UUID PRIMARY KEY,
    repo_id UUID NOT NULL UNIQUE REFERENCES repositories(id) ON DELETE CASCADE,
    scan_on_publish BOOLEAN NOT NULL DEFAULT FALSE,
    quarantine_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    block_severity TEXT NOT NULL DEFAULT 'critical' CHECK (block_severity IN ('critical', 'high', 'medium', 'low')),
    block_unscanned BOOLEAN NOT NULL DEFAULT FALSE,
    require_signature BOOLEAN NOT NULL DEFAULT FALSE,
    scanner_driver TEXT NOT NULL DEFAULT 'builtin' CHECK (scanner_driver IN ('builtin', 'trivy', 'grype')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS vulnerability_scans (
    id UUID PRIMARY KEY,
    repo_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    asset_id UUID REFERENCES assets(id) ON DELETE CASCADE,
    asset_path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    scanner TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'completed', 'failed')),
    critical_count INTEGER NOT NULL DEFAULT 0,
    high_count INTEGER NOT NULL DEFAULT 0,
    medium_count INTEGER NOT NULL DEFAULT 0,
    low_count INTEGER NOT NULL DEFAULT 0,
    unknown_count INTEGER NOT NULL DEFAULT 0,
    findings JSONB NOT NULL DEFAULT '[]'::jsonb,
    error_message TEXT NOT NULL DEFAULT '',
    scanned_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS vulnerability_scans_path_idx ON vulnerability_scans (repo_id, asset_path, created_at DESC);
CREATE INDEX IF NOT EXISTS vulnerability_scans_digest_idx ON vulnerability_scans (repo_id, sha256, created_at DESC);
CREATE TABLE IF NOT EXISTS quarantine_allowlists (
    id UUID PRIMARY KEY,
    repo_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    cve_id TEXT NOT NULL DEFAULT '',
    asset_path TEXT NOT NULL DEFAULT '',
    sha256 TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL,
    created_by TEXT NOT NULL,
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (cve_id <> '' OR asset_path <> '' OR sha256 <> '')
);
CREATE INDEX IF NOT EXISTS quarantine_allowlists_repo_idx ON quarantine_allowlists (repo_id);
CREATE TABLE IF NOT EXISTS asset_sboms (
    id UUID PRIMARY KEY,
    repo_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    asset_id UUID REFERENCES assets(id) ON DELETE CASCADE,
    asset_path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    sbom_format TEXT NOT NULL CHECK (sbom_format IN ('spdx', 'cyclonedx')),
    spec_version TEXT NOT NULL DEFAULT '',
    component_count INTEGER NOT NULL DEFAULT 0,
    document JSONB NOT NULL,
    uploaded_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (repo_id, asset_path, sbom_format)
);
CREATE TABLE IF NOT EXISTS asset_signatures (
    id UUID PRIMARY KEY,
    repo_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    asset_id UUID REFERENCES assets(id) ON DELETE CASCADE,
    asset_path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    scheme TEXT NOT NULL CHECK (scheme IN ('cosign', 'sigstore', 'pgp')),
    key_id TEXT NOT NULL DEFAULT '',
    public_key_pem TEXT NOT NULL DEFAULT '',
    signature TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    payload_raw BYTEA NOT NULL DEFAULT '',
    trusted_by TEXT NOT NULL DEFAULT '',
    verified BOOLEAN NOT NULL DEFAULT FALSE,
    verified_at TIMESTAMPTZ,
    verify_error TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS asset_signatures_path_idx ON asset_signatures (repo_id, asset_path);
CREATE INDEX IF NOT EXISTS asset_signatures_digest_idx ON asset_signatures (repo_id, sha256);
CREATE TABLE IF NOT EXISTS signing_keys (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    repo_id UUID REFERENCES repositories(id) ON DELETE CASCADE,
    algorithm TEXT NOT NULL DEFAULT 'rsa-2048' CHECK (algorithm IN ('rsa-2048', 'rsa-4096', 'ecdsa-p256')),
    fingerprint TEXT NOT NULL,
    key_id TEXT NOT NULL,
    public_key_armored TEXT NOT NULL,
    private_key_pem TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS signing_keys_enabled_repo_idx ON signing_keys (repo_id) WHERE repo_id IS NOT NULL AND enabled;
