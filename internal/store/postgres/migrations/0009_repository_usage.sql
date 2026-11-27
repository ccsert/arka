-- Hold both tables through the backfill and trigger installation. An old writer
-- waiting on either table will maintain the counters when its statement resumes.
LOCK TABLE repositories, assets IN SHARE ROW EXCLUSIVE MODE;
ALTER TABLE repositories
    ADD COLUMN IF NOT EXISTS asset_count bigint NOT NULL DEFAULT 0 CHECK (asset_count >= 0),
    ADD COLUMN IF NOT EXISTS used_bytes bigint NOT NULL DEFAULT 0 CHECK (used_bytes >= 0);

WITH usage AS (
    SELECT r.id, count(a.id) AS n, coalesce(sum(a.size_bytes),0) AS bytes
    FROM repositories r LEFT JOIN assets a ON a.repo_id=r.id GROUP BY r.id
)
UPDATE repositories r SET asset_count=u.n, used_bytes=u.bytes
FROM usage u WHERE r.id=u.id;

CREATE OR REPLACE FUNCTION arka_apply_asset_usage(repo uuid, n bigint, bytes bigint)
RETURNS void LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE projected numeric;
BEGIN
    UPDATE repositories SET asset_count=asset_count+n, used_bytes=used_bytes+bytes
    WHERE id=repo AND (quota_bytes=0 OR used_bytes::numeric+bytes<=quota_bytes);
    IF NOT FOUND THEN
        SELECT used_bytes::numeric+bytes INTO projected FROM repositories WHERE id=repo;
        RAISE EXCEPTION 'repository storage quota exceeded'
            USING ERRCODE='AK001', DETAIL=projected::text;
    END IF;
END $$;

CREATE OR REPLACE FUNCTION arka_assets_inserted() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE usage record;
BEGIN
    FOR usage IN SELECT repo_id,count(*) AS n,sum(size_bytes)::bigint AS bytes
                 FROM inserted GROUP BY repo_id ORDER BY repo_id LOOP
        PERFORM arka_apply_asset_usage(usage.repo_id,usage.n,usage.bytes);
    END LOOP;
    RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION arka_asset_replaced() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    IF NEW.repo_id=OLD.repo_id THEN
        PERFORM arka_apply_asset_usage(NEW.repo_id,0,NEW.size_bytes-OLD.size_bytes);
    ELSE
        UPDATE repositories SET asset_count=asset_count-1, used_bytes=used_bytes-OLD.size_bytes WHERE id=OLD.repo_id;
        PERFORM arka_apply_asset_usage(NEW.repo_id,1,NEW.size_bytes);
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE FUNCTION arka_assets_deleted() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    -- A repository may already be over quota or be undergoing a cascading delete.
    UPDATE repositories r SET asset_count=asset_count-d.n, used_bytes=used_bytes-d.bytes
    FROM (SELECT repo_id,count(*) n,sum(size_bytes) bytes FROM deleted GROUP BY repo_id) d
    WHERE r.id=d.repo_id;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER assets_usage_insert AFTER INSERT ON assets
REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION arka_assets_inserted();
CREATE OR REPLACE TRIGGER assets_usage_update AFTER UPDATE OF size_bytes,repo_id ON assets
FOR EACH ROW EXECUTE FUNCTION arka_asset_replaced();
CREATE OR REPLACE TRIGGER assets_usage_delete AFTER DELETE ON assets
REFERENCING OLD TABLE AS deleted FOR EACH STATEMENT EXECUTE FUNCTION arka_assets_deleted();

CREATE OR REPLACE FUNCTION arka_assets_truncated() RETURNS trigger
LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    UPDATE repositories SET asset_count=0,used_bytes=0 WHERE asset_count<>0 OR used_bytes<>0;
    RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER assets_usage_truncate AFTER TRUNCATE ON assets
FOR EACH STATEMENT EXECUTE FUNCTION arka_assets_truncated();
