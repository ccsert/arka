ALTER TABLE storage_pools
    ADD COLUMN IF NOT EXISTS backend_identity TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS storage_pools_backend_identity_idx
    ON storage_pools (backend_identity) WHERE backend_identity <> '';

CREATE INDEX IF NOT EXISTS blobs_legacy_digest_idx
    ON blobs (sha256, pool_id) WHERE storage_key IS NULL;
