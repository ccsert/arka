-- Published rules stay immutable. Retired versions keep their number and audit identity.
ALTER TABLE retention_definitions ADD COLUMN IF NOT EXISTS archived boolean NOT NULL DEFAULT false;
ALTER TABLE retention_definitions ADD COLUMN IF NOT EXISTS state_revision bigint NOT NULL DEFAULT 0;

-- Guard old replicas too. Archiving takes FOR UPDATE on this same definition
-- before checking for existing bindings in a new statement.
CREATE OR REPLACE FUNCTION arka_require_active_definition() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM 1 FROM retention_definitions WHERE id=NEW.definition_id AND NOT archived FOR SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'retention definition is unavailable';
    END IF;
    RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER retention_active_definition BEFORE INSERT OR UPDATE OF definition_id ON retention_bindings
    FOR EACH ROW EXECUTE FUNCTION arka_require_active_definition();
