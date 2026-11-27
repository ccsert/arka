CREATE TABLE IF NOT EXISTS upload_sessions (
    id UUID PRIMARY KEY,
    repo_id UUID NOT NULL,
    pool_id UUID NOT NULL REFERENCES storage_pools(id),
    target_key TEXT NOT NULL,
    staging_prefix TEXT NOT NULL UNIQUE,
    offset_bytes BIGINT NOT NULL DEFAULT 0 CHECK (offset_bytes >= 0),
    parts_json JSONB NOT NULL DEFAULT '[]',
    sha256_state BYTEA,
    digest TEXT NOT NULL DEFAULT '',
    cancelled BOOLEAN NOT NULL DEFAULT FALSE,
    cleaned BOOLEAN NOT NULL DEFAULT FALSE,
    expires_at TIMESTAMPTZ NOT NULL DEFAULT NOW() + INTERVAL '24 hours',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS upload_sessions_expiry ON upload_sessions(expires_at);
