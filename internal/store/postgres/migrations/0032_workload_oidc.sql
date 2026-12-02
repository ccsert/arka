CREATE TABLE IF NOT EXISTS workload_oidc_providers (
    id                UUID PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE CHECK (name <> ''),
    issuer_url        TEXT NOT NULL CHECK (issuer_url <> ''),
    audience          TEXT NOT NULL CHECK (audience <> ''),
    jwks_url          TEXT NOT NULL DEFAULT '',
    subject_pattern   TEXT NOT NULL DEFAULT '',
    claim_matches     JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(claim_matches) = 'object'),
    principal_user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    scopes            TEXT[] NOT NULL CHECK (
        cardinality(scopes) > 0 AND array_position(scopes, NULL) IS NULL
        AND scopes <@ ARRAY['read', 'write']::TEXT[]
    ),
    max_ttl_seconds   INT NOT NULL DEFAULT 900 CHECK (max_ttl_seconds BETWEEN 60 AND 3600),
    enabled           BOOLEAN NOT NULL DEFAULT TRUE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revision          BIGINT NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS idx_workload_oidc_providers_principal ON workload_oidc_providers(principal_user_id);

ALTER TABLE workload_oidc_providers ADD COLUMN IF NOT EXISTS tokens_revoked_at TIMESTAMPTZ;
ALTER TABLE api_tokens ADD COLUMN IF NOT EXISTS workload_provider_id UUID
    REFERENCES workload_oidc_providers(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS idx_api_tokens_workload_provider ON api_tokens(workload_provider_id)
    WHERE workload_provider_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_api_tokens_workload_expiry ON api_tokens(expires_at)
    WHERE workload_provider_id IS NOT NULL;

CREATE OR REPLACE FUNCTION arka_api_token_policy_changed()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    IF TG_OP = 'INSERT' AND NEW.workload_provider_id IS NOT NULL THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'DELETE' AND OLD.workload_provider_id IS NOT NULL AND OLD.expires_at <= NOW() THEN
        RETURN NULL;
    END IF;
    PERFORM arka_bump_generation('rbac');
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER metadata_token_scope
    AFTER INSERT OR DELETE OR UPDATE OF user_id, token_hash, scopes, expires_at, revoked_at, workload_provider_id ON api_tokens
    FOR EACH ROW EXECUTE FUNCTION arka_api_token_policy_changed();

CREATE OR REPLACE FUNCTION arka_workload_provider_disabling()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    IF (OLD.enabled AND NOT NEW.enabled) OR OLD.principal_user_id <> NEW.principal_user_id THEN
        NEW.tokens_revoked_at := clock_timestamp();
        PERFORM arka_bump_generation('rbac');
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER workload_provider_disabling
    BEFORE UPDATE OF enabled, principal_user_id ON workload_oidc_providers
    FOR EACH ROW EXECUTE FUNCTION arka_workload_provider_disabling();
CREATE OR REPLACE TRIGGER workload_provider_deleted
    AFTER DELETE ON workload_oidc_providers
    FOR EACH ROW EXECUTE FUNCTION arka_policy_changed('rbac');
