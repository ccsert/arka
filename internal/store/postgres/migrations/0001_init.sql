-- Arka v1 clean initial schema.
-- Design invariants:
-- 1. Zero hardcoded format CHECK enums (formats are dynamically registered via spi.FormatRegistry).
-- 2. Single unified model across hosted, proxy, and group repositories.
-- 3. Content-addressable deduplicated blobs backed by pluggable storage pools.
-- 4. Generic migration_sources / migration_jobs supporting Nexus 3 and future registry drivers.

CREATE TABLE IF NOT EXISTS storage_pools (
    id          UUID PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    driver      TEXT NOT NULL,
    config      JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_default  BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS users (
    id            UUID PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    display_name  TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    role          TEXT NOT NULL CHECK (role IN ('admin', 'member')),
    password_hash TEXT NOT NULL,
    disabled      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS api_tokens (
    id           UUID PRIMARY KEY,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    scopes       TEXT[] NOT NULL DEFAULT '{}',
    expires_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_api_tokens_user_id ON api_tokens(user_id);

CREATE TABLE IF NOT EXISTS repositories (
    id              UUID PRIMARY KEY,
    name            TEXT NOT NULL UNIQUE,
    format          TEXT NOT NULL,
    repo_type       TEXT NOT NULL CHECK (repo_type IN ('hosted', 'proxy', 'group')),
    pool_id         UUID NOT NULL REFERENCES storage_pools(id),
    description     TEXT NOT NULL DEFAULT '',
    anonymous_read  BOOLEAN NOT NULL DEFAULT FALSE,
    online          BOOLEAN NOT NULL DEFAULT TRUE,
    upstream_config JSONB,
    format_config   JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_repositories_format ON repositories(format);

CREATE TABLE IF NOT EXISTS group_members (
    group_id    UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    member_id   UUID NOT NULL REFERENCES repositories(id) ON DELETE RESTRICT,
    position    INTEGER NOT NULL,
    PRIMARY KEY (group_id, member_id),
    UNIQUE (group_id, position)
);

CREATE TABLE IF NOT EXISTS repository_grants (
    id          UUID PRIMARY KEY,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    repo_id     UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    permission  TEXT NOT NULL CHECK (permission IN ('read', 'write', 'admin')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, repo_id)
);

CREATE TABLE IF NOT EXISTS blobs (
    id          UUID PRIMARY KEY,
    pool_id     UUID NOT NULL REFERENCES storage_pools(id),
    sha256      TEXT NOT NULL,
    sha1        TEXT NOT NULL,
    md5         TEXT NOT NULL,
    size_bytes  BIGINT NOT NULL CHECK (size_bytes >= 0),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (pool_id, sha256)
);

CREATE TABLE IF NOT EXISTS artifacts (
    id          UUID PRIMARY KEY,
    repo_id     UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    namespace   TEXT NOT NULL DEFAULT '',
    name        TEXT NOT NULL,
    version     TEXT NOT NULL,
    attributes  JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (repo_id, namespace, name, version)
);

CREATE INDEX IF NOT EXISTS idx_artifacts_repo_name ON artifacts(repo_id, name);

CREATE TABLE IF NOT EXISTS assets (
    id            UUID PRIMARY KEY,
    repo_id       UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    artifact_id   UUID REFERENCES artifacts(id) ON DELETE SET NULL,
    blob_id       UUID NOT NULL REFERENCES blobs(id) ON DELETE RESTRICT,
    path          TEXT NOT NULL,
    content_type  TEXT NOT NULL DEFAULT 'application/octet-stream',
    size_bytes    BIGINT NOT NULL CHECK (size_bytes >= 0),
    sha256        TEXT NOT NULL,
    sha1          TEXT NOT NULL,
    md5           TEXT NOT NULL,
    upstream_etag TEXT NOT NULL DEFAULT '',
    cached_at     TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (repo_id, path)
);

CREATE INDEX IF NOT EXISTS idx_assets_repo_path ON assets(repo_id, path text_pattern_ops);
CREATE INDEX IF NOT EXISTS idx_assets_artifact_id ON assets(artifact_id);
CREATE INDEX IF NOT EXISTS idx_assets_blob_id ON assets(blob_id);

CREATE TABLE IF NOT EXISTS migration_sources (
    id           UUID PRIMARY KEY,
    name         TEXT NOT NULL UNIQUE,
    driver       TEXT NOT NULL,
    base_url     TEXT NOT NULL,
    username     TEXT NOT NULL DEFAULT '',
    password     TEXT NOT NULL DEFAULT '',
    bearer_token TEXT NOT NULL DEFAULT '',
    config       JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS migration_jobs (
    id                 UUID PRIMARY KEY,
    source_id          UUID NOT NULL REFERENCES migration_sources(id) ON DELETE CASCADE,
    source_repo_name   TEXT NOT NULL,
    target_repo_id     UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    status             TEXT NOT NULL CHECK (status IN ('pending', 'running', 'completed', 'failed', 'canceled')),
    dry_run            BOOLEAN NOT NULL DEFAULT FALSE,
    continuation_token TEXT NOT NULL DEFAULT '',
    total_discovered   BIGINT NOT NULL DEFAULT 0,
    imported_count     BIGINT NOT NULL DEFAULT 0,
    skipped_count      BIGINT NOT NULL DEFAULT 0,
    failed_count       BIGINT NOT NULL DEFAULT 0,
    bytes_transferred  BIGINT NOT NULL DEFAULT 0,
    last_error         TEXT NOT NULL DEFAULT '',
    started_at         TIMESTAMPTZ,
    completed_at       TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_migration_jobs_created ON migration_jobs(created_at DESC);

CREATE TABLE IF NOT EXISTS audit_events (
    id            UUID PRIMARY KEY,
    actor         TEXT NOT NULL,
    action        TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id   TEXT NOT NULL,
    outcome       TEXT NOT NULL,
    detail        JSONB NOT NULL DEFAULT '{}'::jsonb,
    request_id    TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_events_created ON audit_events(created_at DESC);
