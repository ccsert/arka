CREATE TABLE IF NOT EXISTS migration_cutovers (
    job_id uuid PRIMARY KEY REFERENCES migration_jobs(id) ON DELETE CASCADE,
    target_repo_id uuid NOT NULL UNIQUE REFERENCES repositories(id) ON DELETE CASCADE,
    revision bigint NOT NULL DEFAULT 1,
    mode text NOT NULL CHECK (mode IN ('', 'sync', 'retry')),
    scheduled_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    watermark timestamptz,
    verified_at timestamptz,
    target_evidence text,
    governance_evidence text,
    desired_write_policy text NOT NULL DEFAULT '',
    retry_filter jsonb NOT NULL DEFAULT '{}'
);

CREATE TABLE IF NOT EXISTS migration_reconciliation (
    job_id uuid NOT NULL REFERENCES migration_cutovers(job_id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('asset','user','role','privilege','content_selector','routing_rule','repository_config')),
    item_key text NOT NULL,
    status text NOT NULL CHECK (status IN ('succeeded','failed','manual_required','blocked','skipped')),
    reason text NOT NULL DEFAULT '',
    expression text NOT NULL DEFAULT '',
    retry_count integer NOT NULL DEFAULT 0,
    last_attempt_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    source_modified_at timestamptz,
    revision bigint NOT NULL,
    PRIMARY KEY (job_id, kind, item_key)
);
CREATE INDEX IF NOT EXISTS idx_migration_reconciliation_status
ON migration_reconciliation(job_id, status, kind, item_key);

CREATE TABLE IF NOT EXISTS migration_cutover_teams (
    job_id uuid NOT NULL REFERENCES migration_cutovers(job_id) ON DELETE CASCADE,
    team_id uuid NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    PRIMARY KEY (job_id, team_id),
    UNIQUE (team_id)
);
CREATE TABLE IF NOT EXISTS migration_cutover_grants (
    job_id uuid NOT NULL REFERENCES migration_cutovers(job_id) ON DELETE CASCADE,
    grant_id uuid NOT NULL REFERENCES repository_grants(id) ON DELETE CASCADE,
    PRIMARY KEY (job_id, grant_id),
    UNIQUE (grant_id)
);

CREATE TABLE IF NOT EXISTS migration_cutover_routing (
    rule_id uuid PRIMARY KEY REFERENCES routing_rules(id) ON DELETE CASCADE
);

-- Track byte replacements at the same path and size, including direct uploads
-- after verification. Non-cutover repositories do not acquire generation locks.
CREATE OR REPLACE FUNCTION arka_cutover_assets_changed() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE repo uuid;
BEGIN
    FOR repo IN EXECUTE format(
        'SELECT DISTINCT c.target_repo_id FROM migration_cutovers c JOIN %I a ON a.repo_id=c.target_repo_id ORDER BY 1',
        TG_ARGV[0])
    LOOP
        PERFORM arka_bump_generation('cutover_assets:' || repo::text);
    END LOOP;
    RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER cutover_assets_insert AFTER INSERT ON assets
REFERENCING NEW TABLE AS cutover_inserted FOR EACH STATEMENT EXECUTE FUNCTION arka_cutover_assets_changed('cutover_inserted');
CREATE OR REPLACE TRIGGER cutover_assets_update AFTER UPDATE ON assets
REFERENCING NEW TABLE AS cutover_updated FOR EACH STATEMENT EXECUTE FUNCTION arka_cutover_assets_changed('cutover_updated');
CREATE OR REPLACE TRIGGER cutover_assets_delete AFTER DELETE ON assets
REFERENCING OLD TABLE AS cutover_deleted FOR EACH STATEMENT EXECUTE FUNCTION arka_cutover_assets_changed('cutover_deleted');

CREATE OR REPLACE FUNCTION arka_cutover_remove_access() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    DELETE FROM repository_grants g USING migration_cutover_grants m WHERE g.id=m.grant_id AND m.job_id=OLD.job_id;
    DELETE FROM team_members m USING migration_cutover_teams t WHERE m.team_id=t.team_id AND t.job_id=OLD.job_id;
    RETURN OLD;
END $$;
CREATE OR REPLACE TRIGGER cutover_remove_access BEFORE DELETE ON migration_cutovers
FOR EACH ROW EXECUTE FUNCTION arka_cutover_remove_access();
