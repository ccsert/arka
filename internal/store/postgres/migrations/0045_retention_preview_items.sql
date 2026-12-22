-- Read-only job results. No foreign key to executable retention plans.
CREATE TABLE IF NOT EXISTS retention_preview_items (
    job_id uuid NOT NULL REFERENCES async_jobs(id) ON DELETE CASCADE,
    position bigint NOT NULL,
    path text NOT NULL,
    size_bytes bigint NOT NULL CHECK (size_bytes >= 0),
    policies text[],
    rule_groups integer[],
    derived boolean NOT NULL,
    PRIMARY KEY (job_id,position)
);
CREATE INDEX IF NOT EXISTS retention_preview_expiry ON async_jobs(completed_at)
    WHERE kind='retention_run' AND payload->'dryRun'='true'::jsonb;
