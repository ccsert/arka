-- Arka v0.3 cloud-native operations & horizontal HA schema:
-- 1. Repository storage capacity quotas (soft warning + atomic hard cap).
-- 2. Durable PostgreSQL async job queue claimed across N stateless replicas via FOR UPDATE SKIP LOCKED.
-- 3. Distributed scheduler leases so periodic maintenance runs once per cluster interval.

ALTER TABLE repositories
    ADD COLUMN IF NOT EXISTS quota_bytes BIGINT NOT NULL DEFAULT 0 CHECK (quota_bytes >= 0),
    ADD COLUMN IF NOT EXISTS quota_warn_percent INTEGER NOT NULL DEFAULT 80 CHECK (quota_warn_percent >= 0 AND quota_warn_percent <= 100);

CREATE TABLE IF NOT EXISTS async_jobs (
    id            UUID PRIMARY KEY,
    kind          TEXT NOT NULL CHECK (kind IN ('blob_gc', 'retention_run', 'metadata_reindex', 'webhook_delivery', 'migration_sync')),
    status        TEXT NOT NULL CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'dead_letter', 'canceled')),
    payload       JSONB NOT NULL DEFAULT '{}'::jsonb,
    result        JSONB NOT NULL DEFAULT '{}'::jsonb,
    attempts      INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts  INTEGER NOT NULL DEFAULT 5 CHECK (max_attempts >= 1),
    run_after     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_by     TEXT NOT NULL DEFAULT '',
    locked_at     TIMESTAMPTZ,
    lease_until   TIMESTAMPTZ,
    last_error    TEXT NOT NULL DEFAULT '',
    created_by    TEXT NOT NULL DEFAULT 'system',
    repo_id       UUID REFERENCES repositories(id) ON DELETE SET NULL,
    started_at    TIMESTAMPTZ,
    completed_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_async_jobs_claim ON async_jobs (status, run_after ASC, created_at ASC);
CREATE INDEX IF NOT EXISTS idx_async_jobs_created ON async_jobs (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_async_jobs_kind_status ON async_jobs (kind, status);
CREATE INDEX IF NOT EXISTS idx_async_jobs_repo_id ON async_jobs (repo_id);

CREATE TABLE IF NOT EXISTS scheduler_leases (
    lease_key    TEXT PRIMARY KEY,
    holder_id    TEXT NOT NULL,
    leased_until TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
