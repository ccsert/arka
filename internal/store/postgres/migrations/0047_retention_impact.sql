ALTER TABLE async_jobs DROP CONSTRAINT IF EXISTS async_jobs_kind_check;
ALTER TABLE async_jobs ADD CONSTRAINT async_jobs_kind_check
    CHECK (kind IN ('blob_gc', 'retention_run', 'metadata_reindex', 'webhook_delivery', 'migration_sync', 'vulnerability_scan', 'retention_impact'));

CREATE INDEX IF NOT EXISTS retention_recent_receipts ON retention_run_plans(recorded_at,repo_id)
    WHERE recorded_at IS NOT NULL;

-- Keep aggregates independent of the potentially large candidate arrays.
-- Older receipts fall back to their original JSON for at most 30 days.
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS blocked boolean;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS removed_files bigint;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS removed_bytes bigint;
