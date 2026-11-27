CREATE INDEX IF NOT EXISTS idx_assets_repo_path_pattern ON assets (repo_id, path text_pattern_ops);
