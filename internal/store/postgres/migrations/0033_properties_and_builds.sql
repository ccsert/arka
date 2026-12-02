CREATE TABLE IF NOT EXISTS asset_properties (
    asset_id UUID NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    prop_key TEXT NOT NULL,
    prop_value TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (asset_id, prop_key)
);
CREATE INDEX IF NOT EXISTS asset_properties_lookup_idx ON asset_properties (prop_key, prop_value)
    WHERE octet_length(prop_value) <= 2400;
CREATE INDEX IF NOT EXISTS asset_properties_large_lookup_idx ON asset_properties (prop_key, md5(prop_value))
    WHERE octet_length(prop_value) > 2400;

CREATE TABLE IF NOT EXISTS builds (
    id UUID PRIMARY KEY,
    name TEXT NOT NULL,
    number TEXT NOT NULL,
    status TEXT NOT NULL,
    vcs_url TEXT,
    vcs_revision TEXT,
    vcs_branch TEXT,
    ci_url TEXT,
    started_at TIMESTAMPTZ,
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- Keep the original scope cardinality when repository deletion removes references.
    artifact_count INT NOT NULL,
    repository_dependency_count INT NOT NULL,
    UNIQUE (name, number)
);
CREATE INDEX IF NOT EXISTS builds_page_idx ON builds (created_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS build_properties (
    build_id UUID NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
    prop_key TEXT NOT NULL,
    prop_value TEXT NOT NULL,
    PRIMARY KEY (build_id, prop_key)
);
CREATE INDEX IF NOT EXISTS build_properties_lookup_idx ON build_properties (prop_key, prop_value)
    WHERE octet_length(prop_value) <= 2400;
CREATE INDEX IF NOT EXISTS build_properties_large_lookup_idx ON build_properties (prop_key, md5(prop_value))
    WHERE octet_length(prop_value) > 2400;

CREATE TABLE IF NOT EXISTS build_artifacts (
    id UUID PRIMARY KEY,
    build_id UUID NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
    repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    asset_id UUID REFERENCES assets(id) ON DELETE SET NULL,
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    size_bytes BIGINT NOT NULL,
    module_name TEXT,
    UNIQUE (build_id, repository_id, path)
);
CREATE INDEX IF NOT EXISTS build_artifacts_repository_idx ON build_artifacts (repository_id);
CREATE INDEX IF NOT EXISTS build_artifacts_asset_idx ON build_artifacts (asset_id);

CREATE TABLE IF NOT EXISTS build_dependencies (
    id UUID PRIMARY KEY,
    build_id UUID NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
    repository_id UUID REFERENCES repositories(id) ON DELETE SET NULL,
    path TEXT NOT NULL,
    sha256 TEXT NOT NULL,
    scope TEXT,
    module_name TEXT
);
CREATE INDEX IF NOT EXISTS build_dependencies_build_idx ON build_dependencies (build_id);
CREATE INDEX IF NOT EXISTS build_dependencies_repository_idx ON build_dependencies (repository_id);

CREATE TABLE IF NOT EXISTS build_promotions (
    id UUID PRIMARY KEY,
    build_id UUID NOT NULL REFERENCES builds(id) ON DELETE CASCADE,
    source_repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    target_repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
    status TEXT NOT NULL,
    comment TEXT,
    promoted_count INT NOT NULL,
    skipped_count INT NOT NULL,
    promoted_by UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS build_promotions_build_idx ON build_promotions (build_id, created_at, id);
CREATE INDEX IF NOT EXISTS build_promotions_source_idx ON build_promotions (source_repository_id);
CREATE INDEX IF NOT EXISTS build_promotions_target_idx ON build_promotions (target_repository_id);
