-- Only content-dependent roles need an override. Path rules also cover legacy rows.
ALTER TABLE assets ADD COLUMN IF NOT EXISTS role_override text NOT NULL DEFAULT '';
ALTER TABLE assets ADD COLUMN IF NOT EXISTS variant_attributes jsonb;
