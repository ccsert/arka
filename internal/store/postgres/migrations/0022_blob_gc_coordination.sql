CREATE TABLE IF NOT EXISTS pending_blob_deletes (
    id               UUID PRIMARY KEY,
    pool_id          UUID NOT NULL REFERENCES storage_pools(id),
    sha256           TEXT NOT NULL,
    size_bytes       BIGINT NOT NULL CHECK (size_bytes >= 0),
    created_at       TIMESTAMPTZ NOT NULL,
    owner_pid        INTEGER,
    owner_started_at TIMESTAMPTZ,
    needs_recheck    BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (pool_id, sha256)
);
