-- Each hold protects the original blob by FK, even with an older GC worker.
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS recovery_days integer NOT NULL DEFAULT 0 CHECK (recovery_days BETWEEN 0 AND 30);
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS recover_until timestamptz;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restored_at timestamptz;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restore_token uuid;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restore_actor uuid;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restore_expiry timestamptz;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restore_revision bigint;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restore_policy timestamptz;
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS restore_repository timestamptz;

CREATE TABLE IF NOT EXISTS retention_recovery_files (
    plan_id uuid NOT NULL REFERENCES retention_run_plans(id) ON DELETE RESTRICT,
    repo_id uuid NOT NULL REFERENCES repositories(id) ON DELETE RESTRICT,
    blob_id uuid NOT NULL REFERENCES blobs(id) ON DELETE RESTRICT,
    path text NOT NULL,
    snapshot jsonb NOT NULL,
    properties jsonb NOT NULL,
    PRIMARY KEY (plan_id,path)
);
CREATE INDEX IF NOT EXISTS recovery_files_blob ON retention_recovery_files(blob_id);
CREATE INDEX IF NOT EXISTS recovery_files_repo ON retention_recovery_files(repo_id);
CREATE INDEX IF NOT EXISTS recovery_due ON retention_run_plans(recover_until) WHERE recover_until IS NOT NULL AND restored_at IS NULL;

-- A replica that predates this feature must not commit a protected cleanup
-- without preserving the complete batch. Failure rolls back the publication.
CREATE OR REPLACE FUNCTION arka_check_recovery_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.result IS NOT NULL AND OLD.result IS NULL AND (NEW.result->>'DeletedAssets')::bigint > 0
       AND EXISTS (SELECT 1 FROM retention_policies WHERE id=NEW.policy_id AND recovery_days>0) THEN
        IF NEW.recover_until IS NULL OR (SELECT count(*) FROM retention_recovery_files
            WHERE plan_id=NEW.id AND repo_id=NEW.repo_id) <> (NEW.result->>'DeletedAssets')::bigint THEN
            RAISE EXCEPTION 'protected retention requires a complete recovery snapshot';
        END IF;
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER retention_recovery_receipt BEFORE UPDATE OF result ON retention_run_plans
    FOR EACH ROW EXECUTE FUNCTION arka_check_recovery_receipt();
