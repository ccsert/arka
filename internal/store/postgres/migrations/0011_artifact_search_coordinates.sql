-- 0010 attempts to enable pg_trgm. Keep exact search available when the
-- extension cannot be installed, including installations outside public.
DO $$
DECLARE extension_schema name;
BEGIN
    SELECT n.nspname INTO extension_schema
    FROM pg_extension e JOIN pg_namespace n ON n.oid=e.extnamespace
    WHERE e.extname='pg_trgm';
    IF extension_schema IS NOT NULL THEN
        EXECUTE format('CREATE INDEX IF NOT EXISTS idx_artifacts_search_trgm ON artifacts USING gin
            ((lower(namespace) || chr(31) || lower(name) || chr(31) || lower(version)) %I.gin_trgm_ops)', extension_schema);
    END IF;
END $$;
