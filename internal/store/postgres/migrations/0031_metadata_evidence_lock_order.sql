-- Use the compatibility generation as the first lock in every shared
-- evidence trigger. A scan that writes findings and then licenses already
-- owns that lock when it reaches the second evidence write.
CREATE OR REPLACE FUNCTION arka_metadata_shared_changed()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    changed boolean;
BEGIN
    CASE TG_OP
        WHEN 'TRUNCATE' THEN changed := true;
        WHEN 'UPDATE' THEN
            SELECT EXISTS (SELECT * FROM metadata_changed EXCEPT ALL SELECT * FROM metadata_previous) INTO changed;
        ELSE
            SELECT EXISTS (SELECT 1 FROM metadata_changed) INTO changed;
    END CASE;
    IF changed THEN
        PERFORM arka_bump_generation('metadata-shared-evidence');
        PERFORM arka_bump_generation(TG_ARGV[0]);
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS metadata_legacy_evidence_truncate ON signing_keys;
DROP TRIGGER IF EXISTS metadata_legacy_evidence_truncate ON scanner_artifact_evidence;
DROP TRIGGER IF EXISTS metadata_legacy_evidence_truncate ON scanner_asset_licenses;

CREATE OR REPLACE TRIGGER metadata_evidence_truncate AFTER TRUNCATE ON signing_keys
    FOR EACH STATEMENT EXECUTE FUNCTION arka_metadata_shared_changed('metadata-signing-keys');
CREATE OR REPLACE TRIGGER metadata_evidence_truncate AFTER TRUNCATE ON scanner_artifact_evidence
    FOR EACH STATEMENT EXECUTE FUNCTION arka_metadata_shared_changed('metadata-shared-findings');
CREATE OR REPLACE TRIGGER metadata_evidence_truncate AFTER TRUNCATE ON scanner_asset_licenses
    FOR EACH STATEMENT EXECUTE FUNCTION arka_metadata_shared_changed('metadata-shared-licenses');
