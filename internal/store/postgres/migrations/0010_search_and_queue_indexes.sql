DROP INDEX IF EXISTS idx_assets_repo_path;
CREATE INDEX IF NOT EXISTS idx_assets_artifact_repo_path ON assets (artifact_id,repo_id,path) WHERE artifact_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_audit_events_created_id ON audit_events (created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS idx_async_jobs_queued ON async_jobs (run_after,created_at,id) WHERE status='queued';
CREATE INDEX IF NOT EXISTS idx_async_jobs_expiring ON async_jobs (lease_until) WHERE status='running' AND lease_until IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_async_jobs_active_migration ON async_jobs ((payload->>'migrationJobId'))
    WHERE kind='migration_sync' AND status IN ('queued','running');

DO $$
DECLARE extension_schema name;
BEGIN
    SELECT n.nspname INTO extension_schema FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace
    WHERE e.extname='pg_trgm';
    IF extension_schema IS NULL THEN
        BEGIN
            CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;
            extension_schema:='public';
        EXCEPTION WHEN insufficient_privilege OR feature_not_supported OR undefined_file THEN
            RAISE NOTICE 'pg_trgm unavailable. Substring searches will use their unindexed plan.';
            RETURN;
        END;
    END IF;
    EXECUTE format('CREATE INDEX IF NOT EXISTS idx_assets_path_trgm ON assets USING gin (lower(path) %I.gin_trgm_ops)',extension_schema);
    EXECUTE format('CREATE INDEX IF NOT EXISTS idx_audit_text_trgm ON audit_events USING gin
        ((actor || chr(31) || action || chr(31) || resource_type || chr(31) || resource_id || chr(31) || request_id) %I.gin_trgm_ops)',extension_schema);
END $$;

-- PostgreSQL folds duplicate channel/payload notifications within a transaction.
CREATE OR REPLACE FUNCTION arka_jobs_ready() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('arka_jobs','ready');
    RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER jobs_ready_insert AFTER INSERT ON async_jobs
FOR EACH STATEMENT EXECUTE FUNCTION arka_jobs_ready();
CREATE OR REPLACE TRIGGER jobs_ready_retry AFTER UPDATE OF status,run_after ON async_jobs
FOR EACH ROW WHEN (NEW.status='queued') EXECUTE FUNCTION arka_jobs_ready();
