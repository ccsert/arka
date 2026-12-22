ALTER TABLE async_jobs
    ADD COLUMN IF NOT EXISTS acknowledged_at timestamptz,
    ADD COLUMN IF NOT EXISTS acknowledged_by text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS acknowledgement_reason text NOT NULL DEFAULT '';

-- Reset the active acknowledgement after a retry even during a binary rollback,
-- when the existing worker and old retry endpoint do not know about these fields.
CREATE OR REPLACE FUNCTION arka_clear_job_acknowledgement() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    IF NEW.status NOT IN ('failed', 'dead_letter') THEN
        NEW.acknowledged_at := NULL;
        NEW.acknowledged_by := '';
        NEW.acknowledgement_reason := '';
    END IF;
    RETURN NEW;
END $$;

CREATE OR REPLACE TRIGGER async_jobs_reset_acknowledgement
    BEFORE UPDATE OF status ON async_jobs
    FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status AND OLD.acknowledged_at IS NOT NULL)
    EXECUTE FUNCTION arka_clear_job_acknowledgement();
