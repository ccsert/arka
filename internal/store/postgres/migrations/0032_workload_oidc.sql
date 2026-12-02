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
