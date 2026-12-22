-- Only a claim moved out of the registered blob inventory qualifies for the
-- pool's confirmed GC totals. Pending writes and replaced generations do not.
ALTER TABLE pending_blob_deletes ADD COLUMN IF NOT EXISTS was_registered boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS storage_pool_daily (
    pool_id uuid NOT NULL REFERENCES storage_pools(id) ON DELETE CASCADE,
    day date NOT NULL,
    sampled_at timestamptz,
    registered_bytes bigint NOT NULL DEFAULT 0,
    logical_bytes bigint NOT NULL DEFAULT 0,
    removed_files bigint NOT NULL DEFAULT 0,
    removed_bytes bigint NOT NULL DEFAULT 0,
    restored_files bigint NOT NULL DEFAULT 0,
    restored_bytes bigint NOT NULL DEFAULT 0,
    collected_blobs bigint NOT NULL DEFAULT 0,
    collected_bytes bigint NOT NULL DEFAULT 0,
    PRIMARY KEY(pool_id, day)
);
CREATE INDEX IF NOT EXISTS storage_pool_daily_expiry ON storage_pool_daily(day);
