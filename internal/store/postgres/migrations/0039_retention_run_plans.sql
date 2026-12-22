-- Manual previews are scoped to one actor, one policy revision and one catalog snapshot.
-- Scheduled retries use the job UUID and the system actor.
CREATE TABLE IF NOT EXISTS retention_run_plans (
    id uuid PRIMARY KEY,
    repo_id uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    actor_id uuid NOT NULL,
    policy_id uuid NOT NULL REFERENCES retention_policies(id) ON DELETE CASCADE,
    policy_updated_at timestamptz NOT NULL,
    revision bigint NOT NULL,
    fingerprint bytea NOT NULL,
    evaluated_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    result jsonb
);
CREATE INDEX IF NOT EXISTS retention_run_plans_expiry ON retention_run_plans (expires_at);
