-- Keep legacy scheduling disabled. One daily claim covers all pinned versions.
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS shared_schedule jsonb;
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS shared_day text;
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS shared_job uuid;
CREATE INDEX IF NOT EXISTS retention_daily ON retention_policies (repo_id)
    WHERE library_managed AND shared_schedule IS NOT NULL;

ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS recorded_at timestamptz;
CREATE INDEX IF NOT EXISTS retention_history ON retention_run_plans (repo_id, recorded_at DESC, id DESC)
    WHERE recorded_at IS NOT NULL;
