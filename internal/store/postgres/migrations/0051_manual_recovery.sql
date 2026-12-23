-- NULL denotes a retention run. Manual batches cannot authorize cleanup.
ALTER TABLE retention_run_plans ADD COLUMN IF NOT EXISTS manual_target text;

-- These two guards validate automated or manually confirmed retention plans.
-- Explicit catalog deletes do not evaluate cleanup policy rules. The recovery
-- snapshot trigger still runs for every protected batch.
CREATE OR REPLACE TRIGGER retention_protection_receipt BEFORE UPDATE OF result ON retention_run_plans
    FOR EACH ROW WHEN (NEW.manual_target IS NULL) EXECUTE FUNCTION arka_check_retention_protection();
CREATE OR REPLACE TRIGGER retention_hold_receipt BEFORE UPDATE OF result ON retention_run_plans
    FOR EACH ROW WHEN (NEW.manual_target IS NULL) EXECUTE FUNCTION arka_check_retention_holds();
