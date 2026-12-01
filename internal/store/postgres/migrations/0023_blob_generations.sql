-- NULL storage_key preserves the original digest address. Pause writes and Blob
-- GC during rollout, then resume once every serving and worker replica is upgraded.
-- A pre-generation binary cannot read a new address or safely collect its row.
ALTER TABLE blobs ADD COLUMN IF NOT EXISTS storage_key TEXT;
ALTER TABLE pending_blob_deletes
    ADD COLUMN IF NOT EXISTS storage_key TEXT,
    ADD COLUMN IF NOT EXISTS write_unconfirmed BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS gc_claimed BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS retry_after TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS attempt_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS last_error TEXT NOT NULL DEFAULT '',
    DROP CONSTRAINT IF EXISTS pending_blob_deletes_pool_id_sha256_key;

CREATE UNIQUE INDEX IF NOT EXISTS pending_blob_deletes_legacy_key
    ON pending_blob_deletes (pool_id, sha256) WHERE storage_key IS NULL;
CREATE INDEX IF NOT EXISTS pending_blob_deletes_retry_queue
    ON pending_blob_deletes (retry_after, created_at, id);
