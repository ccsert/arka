ALTER TABLE repositories ADD COLUMN IF NOT EXISTS write_policy TEXT NOT NULL DEFAULT 'allow'
    CHECK (write_policy IN ('allow','allow_once','deny'));
