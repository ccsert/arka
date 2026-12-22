-- Published definitions are immutable. A repository pins a specific version.
CREATE TABLE IF NOT EXISTS retention_definitions (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    version integer NOT NULL CHECK (version > 0),
    path_prefix text NOT NULL,
    protect_only boolean NOT NULL,
    keep_latest integer NOT NULL CHECK (keep_latest >= 0),
    max_age_days integer NOT NULL CHECK (max_age_days >= 0),
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (name,version)
);
CREATE TABLE IF NOT EXISTS retention_bindings (
    repo_id uuid NOT NULL REFERENCES retention_policies(repo_id) ON DELETE CASCADE,
    definition_id uuid NOT NULL REFERENCES retention_definitions(id) ON DELETE RESTRICT,
    PRIMARY KEY (repo_id, definition_id)
);
CREATE INDEX IF NOT EXISTS retention_bindings_definition ON retention_bindings(definition_id);
-- The old single policy remains disabled, so rollback cannot activate deletion.
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS library_managed boolean NOT NULL DEFAULT false;
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='retention_library_legacy_disabled'
                   AND conrelid='retention_policies'::regclass) THEN
        ALTER TABLE retention_policies ADD CONSTRAINT retention_library_legacy_disabled
          CHECK (NOT library_managed OR (NOT enabled AND NOT manual_only
            AND NOT COALESCE((combined_rules->>'enabled')::boolean,false)));
    END IF;
END $$;
