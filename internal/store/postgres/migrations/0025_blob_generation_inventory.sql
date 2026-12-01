CREATE INDEX IF NOT EXISTS blobs_storage_key_idx
    ON blobs (storage_key) WHERE storage_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS pending_blob_deletes_storage_key_idx
    ON pending_blob_deletes (storage_key) WHERE storage_key IS NOT NULL;
