CREATE INDEX IF NOT EXISTS idx_assets_sha256 ON assets(sha256);
CREATE INDEX IF NOT EXISTS idx_assets_sha1 ON assets(sha1);
CREATE INDEX IF NOT EXISTS idx_assets_md5 ON assets(md5);
CREATE INDEX IF NOT EXISTS idx_artifacts_coordinates ON artifacts(namespace, name, version);

ALTER TABLE retention_policies
    ADD COLUMN IF NOT EXISTS include_regex TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS exclude_regex TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS min_size_bytes BIGINT NOT NULL DEFAULT 0 CHECK (min_size_bytes >= 0);
