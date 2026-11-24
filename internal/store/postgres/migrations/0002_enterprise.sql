-- Arka v1.1 enterprise foundation schema: Webhooks, Retention Policies, OIDC Providers.

CREATE TABLE IF NOT EXISTS webhooks (
    id          UUID PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    url         TEXT NOT NULL,
    secret      TEXT NOT NULL DEFAULT '',
    events      TEXT[] NOT NULL DEFAULT '{}',
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id            UUID PRIMARY KEY,
    webhook_id    UUID NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    event_action  TEXT NOT NULL,
    payload       JSONB NOT NULL,
    status_code   INTEGER NOT NULL DEFAULT 0,
    success       BOOLEAN NOT NULL DEFAULT FALSE,
    error_message TEXT NOT NULL DEFAULT '',
    duration_ms   BIGINT NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_webhook ON webhook_deliveries(webhook_id, created_at DESC);

CREATE TABLE IF NOT EXISTS retention_policies (
    id                  UUID PRIMARY KEY,
    repo_id             UUID NOT NULL UNIQUE REFERENCES repositories(id) ON DELETE CASCADE,
    enabled             BOOLEAN NOT NULL DEFAULT TRUE,
    max_age_days        INTEGER NOT NULL DEFAULT 0 CHECK (max_age_days >= 0),
    keep_last_versions  INTEGER NOT NULL DEFAULT 0 CHECK (keep_last_versions >= 0),
    path_prefix         TEXT NOT NULL DEFAULT '',
    last_run_at         TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS oidc_providers (
    id             UUID PRIMARY KEY,
    name           TEXT NOT NULL UNIQUE,
    issuer_url     TEXT NOT NULL,
    client_id      TEXT NOT NULL,
    client_secret  TEXT NOT NULL DEFAULT '',
    redirect_url   TEXT NOT NULL,
    scopes         TEXT[] NOT NULL DEFAULT ARRAY['openid', 'profile', 'email'],
    default_role   TEXT NOT NULL DEFAULT 'member' CHECK (default_role IN ('admin', 'member')),
    admin_groups   TEXT[] NOT NULL DEFAULT '{}',
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
