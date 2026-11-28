ALTER TABLE security_policies
    ADD COLUMN IF NOT EXISTS policy_revision BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS group_scan_reuse BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS ignored_vulnerability_ids TEXT[] NOT NULL DEFAULT '{}';

ALTER TABLE security_policies DROP CONSTRAINT IF EXISTS security_policies_scanner_driver_check;
ALTER TABLE security_policies ADD CONSTRAINT security_policies_scanner_driver_check
    CHECK (scanner_driver IN ('builtin', 'trivy', 'grype', 'sidecar'));

-- Raw findings and SBOMs are content evidence. Repository decisions use the
-- current repository policy and are deliberately never copied between repos.
CREATE TABLE IF NOT EXISTS scanner_artifact_evidence (
    sha256 TEXT NOT NULL,
    input_profile TEXT NOT NULL,
    scanner_engine TEXT NOT NULL,
    engine_version TEXT NOT NULL,
    database_version TEXT NOT NULL,
    database_built_at TIMESTAMPTZ NOT NULL,
    findings JSONB NOT NULL,
    cyclonedx JSONB NOT NULL,
    spdx JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (sha256, input_profile, engine_version, database_version)
);
ALTER TABLE scanner_artifact_evidence
    ADD COLUMN IF NOT EXISTS cyclonedx_sha256 TEXT GENERATED ALWAYS AS (encode(sha256(substring(jsonb_send(cyclonedx) from 2)), 'hex')) STORED,
    ADD COLUMN IF NOT EXISTS spdx_sha256 TEXT GENERATED ALWAYS AS (encode(sha256(substring(jsonb_send(spdx) from 2)), 'hex')) STORED;

CREATE INDEX IF NOT EXISTS scanner_evidence_latest_idx ON scanner_artifact_evidence
    (sha256, input_profile, database_built_at DESC, created_at DESC);

ALTER TABLE vulnerability_scans
    ADD COLUMN IF NOT EXISTS policy_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS scanner_engine TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS scanner_engine_version TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS scanner_db_version TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS scanner_input_profile TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS reused BOOLEAN NOT NULL DEFAULT FALSE;
