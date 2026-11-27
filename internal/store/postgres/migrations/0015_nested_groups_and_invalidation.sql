CREATE TABLE IF NOT EXISTS policy_generations (
    scope_key text PRIMARY KEY,
    generation bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE OR REPLACE FUNCTION arka_bump_generation(scope text) RETURNS void
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    INSERT INTO policy_generations(scope_key) VALUES(scope)
    ON CONFLICT(scope_key) DO UPDATE SET generation=policy_generations.generation+1, updated_at=now();
    PERFORM pg_notify('arka_invalidation',scope);
END $$;
CREATE OR REPLACE FUNCTION arka_policy_changed() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    IF TG_ARGV[0]='repo' THEN
        PERFORM arka_bump_generation('repo:' || COALESCE(NEW.id,OLD.id)::text);
    ELSE
        PERFORM arka_bump_generation(TG_ARGV[0]);
    END IF;
    RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER repository_policy AFTER INSERT OR DELETE OR UPDATE OF anonymous_read,online,upstream_config,format_config,write_policy,updated_at ON repositories
FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('repo');
CREATE OR REPLACE TRIGGER grant_policy AFTER INSERT OR UPDATE OR DELETE ON repository_grants FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
CREATE OR REPLACE TRIGGER team_policy AFTER INSERT OR UPDATE OR DELETE ON teams FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
CREATE OR REPLACE TRIGGER member_policy AFTER INSERT OR UPDATE OR DELETE ON team_members FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
CREATE OR REPLACE TRIGGER user_policy AFTER INSERT OR DELETE OR UPDATE OF role,disabled ON users FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
CREATE INDEX IF NOT EXISTS idx_group_members_member ON group_members(member_id);
