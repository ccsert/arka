-- Asset changes bump only their repository. Using transition tables preserves
-- one increment per repository for a multi-asset publication or deletion.
CREATE OR REPLACE FUNCTION arka_metadata_assets_changed()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    repo uuid;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        FOR repo IN
            SELECT DISTINCT repo_id FROM (
                SELECT n.repo_id FROM metadata_new n JOIN metadata_old o USING (id)
                WHERE (n.repo_id, n.path, n.blob_id, n.artifact_id, n.sha256, n.sha1, n.md5,
                       n.size_bytes, n.created_at, n.updated_at, n.content_type, n.upstream_etag)
                   IS DISTINCT FROM
                      (o.repo_id, o.path, o.blob_id, o.artifact_id, o.sha256, o.sha1, o.md5,
                       o.size_bytes, o.created_at, o.updated_at, o.content_type, o.upstream_etag)
                UNION ALL
                SELECT o.repo_id FROM metadata_new n JOIN metadata_old o USING (id)
                WHERE n.repo_id <> o.repo_id
            ) changed ORDER BY repo_id
        LOOP
            PERFORM arka_bump_generation('metadata:' || repo::text);
        END LOOP;
    ELSE
        FOR repo IN SELECT DISTINCT repo_id FROM metadata_rows ORDER BY repo_id LOOP
            PERFORM arka_bump_generation('metadata:' || repo::text);
        END LOOP;
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER metadata_assets_insert AFTER INSERT ON assets
    REFERENCING NEW TABLE AS metadata_rows FOR EACH STATEMENT EXECUTE FUNCTION arka_metadata_assets_changed();
CREATE OR REPLACE TRIGGER metadata_assets_delete AFTER DELETE ON assets
    REFERENCING OLD TABLE AS metadata_rows FOR EACH STATEMENT EXECUTE FUNCTION arka_metadata_assets_changed();
CREATE OR REPLACE TRIGGER metadata_assets_update AFTER UPDATE ON assets
    REFERENCING NEW TABLE AS metadata_new OLD TABLE AS metadata_old FOR EACH STATEMENT EXECUTE FUNCTION arka_metadata_assets_changed();

CREATE OR REPLACE FUNCTION arka_metadata_policy_changed()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    PERFORM arka_bump_generation('metadata-evidence:' || COALESCE(NEW.repo_id,OLD.repo_id)::text);
    IF TG_OP = 'UPDATE' AND OLD.repo_id <> NEW.repo_id THEN
        PERFORM arka_bump_generation('metadata-evidence:' || OLD.repo_id::text);
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER metadata_security_policy AFTER INSERT OR UPDATE OR DELETE ON security_policies
    FOR EACH ROW EXECUTE FUNCTION arka_metadata_policy_changed();
CREATE OR REPLACE TRIGGER metadata_quarantine_allowlist AFTER INSERT OR UPDATE OR DELETE ON quarantine_allowlists
    FOR EACH ROW EXECUTE FUNCTION arka_metadata_policy_changed();
CREATE OR REPLACE TRIGGER metadata_vulnerability_scans AFTER INSERT OR UPDATE OR DELETE ON vulnerability_scans
    FOR EACH ROW EXECUTE FUNCTION arka_metadata_policy_changed();
CREATE OR REPLACE TRIGGER metadata_asset_signatures AFTER INSERT OR UPDATE OR DELETE ON asset_signatures
    FOR EACH ROW EXECUTE FUNCTION arka_metadata_policy_changed();
CREATE OR REPLACE TRIGGER metadata_signing_keys AFTER INSERT OR UPDATE OR DELETE ON signing_keys
    FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed('metadata-shared-evidence');
CREATE OR REPLACE TRIGGER metadata_scanner_artifact_evidence AFTER INSERT OR UPDATE OR DELETE ON scanner_artifact_evidence
    FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed('metadata-shared-evidence');
CREATE OR REPLACE TRIGGER metadata_scanner_asset_licenses AFTER INSERT OR UPDATE OR DELETE ON scanner_asset_licenses
    FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed('metadata-shared-evidence');
CREATE OR REPLACE TRIGGER metadata_assets_truncate AFTER TRUNCATE ON assets
    FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed('metadata-shared-evidence');

-- A topology or binding change advances monotonically, even if a later
-- transaction restores the old value while a request is materializing.
CREATE OR REPLACE FUNCTION arka_metadata_group_changed()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    PERFORM arka_bump_generation('repo:' || COALESCE(NEW.group_id,OLD.group_id)::text);
    IF TG_OP = 'UPDATE' AND OLD.group_id <> NEW.group_id THEN
        PERFORM arka_bump_generation('repo:' || OLD.group_id::text);
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER metadata_group_members AFTER INSERT OR UPDATE OR DELETE ON group_members
    FOR EACH ROW EXECUTE FUNCTION arka_metadata_group_changed();
CREATE OR REPLACE TRIGGER metadata_repository_binding
    AFTER UPDATE OF name, format, repo_type, pool_id, proxy_policy, routing_rule_id ON repositories
    FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('repo');
CREATE OR REPLACE TRIGGER metadata_decoded_routing AFTER INSERT OR UPDATE OR DELETE ON migration_cutover_routing
    FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed('routing_rules');

CREATE OR REPLACE TRIGGER metadata_token_scope
    AFTER INSERT OR DELETE OR UPDATE OF user_id, token_hash, scopes, expires_at, revoked_at ON api_tokens
    FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
