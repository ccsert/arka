-- A statement with no changed rows must not take a shared generation lock.
-- Separate generations let catalog readers subscribe only to evidence they use.
CREATE OR REPLACE FUNCTION arka_metadata_shared_changed()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    changed boolean;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        SELECT EXISTS (SELECT * FROM metadata_changed EXCEPT ALL SELECT * FROM metadata_previous) INTO changed;
    ELSE
        SELECT EXISTS (SELECT 1 FROM metadata_changed) INTO changed;
    END IF;
    IF changed THEN
        PERFORM arka_bump_generation(TG_ARGV[0]);
        -- Keep readers running the previous binary safe during an upgrade.
        PERFORM arka_bump_generation('metadata-shared-evidence');
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS metadata_signing_keys ON signing_keys;
DROP TRIGGER IF EXISTS metadata_scanner_artifact_evidence ON scanner_artifact_evidence;
DROP TRIGGER IF EXISTS metadata_scanner_asset_licenses ON scanner_asset_licenses;

DO $$
DECLARE
    evidence record;
BEGIN
    FOR evidence IN
        SELECT * FROM (VALUES
            ('signing_keys', 'metadata-signing-keys'),
            ('scanner_artifact_evidence', 'metadata-shared-findings'),
            ('scanner_asset_licenses', 'metadata-shared-licenses')
        ) AS sources(table_name, generation)
    LOOP
        EXECUTE format('CREATE OR REPLACE TRIGGER metadata_evidence_insert AFTER INSERT ON %I
            REFERENCING NEW TABLE AS metadata_changed FOR EACH STATEMENT
            EXECUTE FUNCTION arka_metadata_shared_changed(%L)', evidence.table_name, evidence.generation);
        EXECUTE format('CREATE OR REPLACE TRIGGER metadata_evidence_delete AFTER DELETE ON %I
            REFERENCING OLD TABLE AS metadata_changed FOR EACH STATEMENT
            EXECUTE FUNCTION arka_metadata_shared_changed(%L)', evidence.table_name, evidence.generation);
        EXECUTE format('CREATE OR REPLACE TRIGGER metadata_evidence_update AFTER UPDATE ON %I
            REFERENCING NEW TABLE AS metadata_changed OLD TABLE AS metadata_previous FOR EACH STATEMENT
            EXECUTE FUNCTION arka_metadata_shared_changed(%L)', evidence.table_name, evidence.generation);
        EXECUTE format('CREATE OR REPLACE TRIGGER metadata_evidence_truncate AFTER TRUNCATE ON %I
            FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed(%L)', evidence.table_name, evidence.generation);
        EXECUTE format('CREATE OR REPLACE TRIGGER metadata_legacy_evidence_truncate AFTER TRUNCATE ON %I
            FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed(%L)', evidence.table_name, 'metadata-shared-evidence');
    END LOOP;
END $$;

CREATE OR REPLACE TRIGGER metadata_all_assets_truncate AFTER TRUNCATE ON assets
    FOR EACH STATEMENT EXECUTE FUNCTION arka_policy_changed('metadata-all-assets');
