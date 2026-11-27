CREATE TABLE IF NOT EXISTS release_age_evidence (
    repo_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    upstream_url_sha256 bytea NOT NULL,
    evidence_key_sha256 bytea NOT NULL,
    published_at timestamptz NOT NULL,
    verified_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (repo_id, upstream_url_sha256, evidence_key_sha256)
);
