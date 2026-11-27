CREATE TABLE IF NOT EXISTS routing_rules (
    id uuid PRIMARY KEY,
    name text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT '',
    mode text NOT NULL CHECK(mode IN ('allow','block')),
    matchers jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE repositories ADD COLUMN IF NOT EXISTS routing_rule_id uuid REFERENCES routing_rules(id),
    ADD COLUMN IF NOT EXISTS proxy_policy jsonb NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS idx_repository_routing_rule ON repositories(routing_rule_id) WHERE routing_rule_id IS NOT NULL;
CREATE OR REPLACE TRIGGER routing_rules_policy AFTER INSERT OR UPDATE OR DELETE ON routing_rules
FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('routing_rules');
CREATE TABLE IF NOT EXISTS system_settings (
    key text PRIMARY KEY,
    value_json jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE OR REPLACE TRIGGER outbound_proxy_policy AFTER INSERT OR UPDATE OR DELETE ON system_settings
FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('system_proxy');
