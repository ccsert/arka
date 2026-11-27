CREATE TABLE IF NOT EXISTS content_selectors(
 id uuid PRIMARY KEY,
 name text NOT NULL UNIQUE,
 description text NOT NULL DEFAULT '',
 expression text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE repository_grants ADD COLUMN IF NOT EXISTS selector_id uuid REFERENCES content_selectors(id);
-- NULLS NOT DISTINCT preserves legacy grant identities alongside multiple selectors.
DROP INDEX IF EXISTS idx_repository_grants_user_scope;
DROP INDEX IF EXISTS idx_repository_grants_team_scope;
CREATE UNIQUE INDEX IF NOT EXISTS idx_grant_user_selector ON repository_grants(user_id,repo_id,path_prefix,selector_id) NULLS NOT DISTINCT WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_grant_team_selector ON repository_grants(team_id,repo_id,path_prefix,selector_id) NULLS NOT DISTINCT WHERE team_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_repository_grants_selector ON repository_grants(selector_id) WHERE selector_id IS NOT NULL;
CREATE OR REPLACE TRIGGER selector_policy AFTER INSERT OR UPDATE OR DELETE ON content_selectors FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
ALTER TABLE teams ADD COLUMN IF NOT EXISTS capabilities text[] NOT NULL DEFAULT '{}';
