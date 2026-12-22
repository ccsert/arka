ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS combined_rules jsonb;

-- Make a binary rollback fail closed: the previous scheduler reads enabled
-- without knowing about the extra selection groups or the protection semantics.
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'retention_combined_legacy_disabled' AND conrelid = 'retention_policies'::regclass
    ) THEN
        ALTER TABLE retention_policies
        ADD CONSTRAINT retention_combined_legacy_disabled CHECK (combined_rules IS NULL OR NOT enabled);
    END IF;
END $$;
