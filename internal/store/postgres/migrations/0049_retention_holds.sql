-- A hold follows a path and its reviewed digest. Reusing the path with
-- different content does not transfer the hold. Release remains possible
-- after manual deletion. Revisions never repeat after release and recreation.
CREATE SEQUENCE IF NOT EXISTS retention_hold_revision;
CREATE TABLE IF NOT EXISTS retention_holds (
    repo_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    path text NOT NULL,
    sha256 text NOT NULL,
    revision bigint NOT NULL DEFAULT nextval('retention_hold_revision'),
    expires_at timestamptz,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(repo_id,path)
);
CREATE INDEX IF NOT EXISTS retention_holds_expiry ON retention_holds(repo_id, expires_at, path);

-- A pre-upgrade worker cannot execute a sweep without evaluating holds,
-- including indirect changes to a grouped file or its metadata.
CREATE OR REPLACE FUNCTION arka_check_retention_holds() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.result IS NULL AND NEW.result IS NOT NULL
       AND (NEW.result->>'HoldsChecked') IS DISTINCT FROM 'true'
       AND EXISTS(SELECT 1 FROM retention_holds WHERE repo_id=NEW.repo_id
           AND (expires_at IS NULL OR expires_at>transaction_timestamp())) THEN
        RAISE EXCEPTION 'retention worker does not support file holds';
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER retention_hold_receipt BEFORE UPDATE OF result ON retention_run_plans
    FOR EACH ROW EXECUTE FUNCTION arka_check_retention_holds();
