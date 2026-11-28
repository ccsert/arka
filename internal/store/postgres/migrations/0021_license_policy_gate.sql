ALTER TABLE security_policies
    ADD COLUMN IF NOT EXISTS license_policy_mode TEXT NOT NULL DEFAULT 'off'
        CHECK (license_policy_mode IN ('off', 'audit', 'enforce')),
    ADD COLUMN IF NOT EXISTS allowed_licenses TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS denied_licenses TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS block_unknown_license BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS license_exemptions JSONB NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(license_exemptions) = 'array');

CREATE TABLE IF NOT EXISTS scanner_asset_licenses (
    sha256 TEXT NOT NULL,
    input_profile TEXT NOT NULL,
    engine_version TEXT NOT NULL,
    database_version TEXT NOT NULL,
    evidence JSONB NOT NULL,
    PRIMARY KEY (sha256, input_profile, engine_version, database_version),
    FOREIGN KEY (sha256, input_profile, engine_version, database_version)
        REFERENCES scanner_artifact_evidence (sha256, input_profile, engine_version, database_version)
        ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS vulnerability_scans_license_evidence_idx
    ON vulnerability_scans (repo_id, asset_path, sha256, scanned_at DESC, created_at DESC, id DESC)
    INCLUDE (scanner_input_profile, scanner_engine_version, scanner_db_version)
    WHERE scanner = 'sidecar' AND status = 'completed';
