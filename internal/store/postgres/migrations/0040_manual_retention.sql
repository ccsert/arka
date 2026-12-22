-- Older schedulers must see manual policies as disabled, including the
-- embedded enabled flag for combined groups.
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS manual_only boolean NOT NULL DEFAULT false;
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname='retention_manual_legacy_disabled'
                   AND conrelid='retention_policies'::regclass) THEN
        ALTER TABLE retention_policies ADD CONSTRAINT retention_manual_legacy_disabled
          CHECK (NOT manual_only OR (NOT enabled AND NOT COALESCE((combined_rules->>'enabled')::boolean,false)));
    END IF;
END $$;
