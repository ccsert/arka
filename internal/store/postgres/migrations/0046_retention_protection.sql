ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS build_protection text NOT NULL DEFAULT 'off'
    CHECK (build_protection IN ('off','promoted','all'));
ALTER TABLE retention_policies ADD COLUMN IF NOT EXISTS protected_prefix text NOT NULL DEFAULT '';

-- An older worker must roll back its entire publication when it doesn't know
-- about the repository's additional retention protections.
CREATE OR REPLACE FUNCTION arka_check_retention_protection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.result IS NULL AND NEW.result IS NOT NULL
       AND (NEW.result->>'ProtectionChecked') IS DISTINCT FROM 'true'
       AND EXISTS (SELECT 1 FROM retention_policies WHERE id=NEW.policy_id
                   AND (build_protection <> 'off' OR protected_prefix <> '')) THEN
        RAISE EXCEPTION 'retention worker does not support repository protections';
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER retention_protection_receipt BEFORE UPDATE OF result ON retention_run_plans
    FOR EACH ROW EXECUTE FUNCTION arka_check_retention_protection();
