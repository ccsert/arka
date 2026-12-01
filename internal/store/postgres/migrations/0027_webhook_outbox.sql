-- Delivery jobs are the outbox. A committed job is immediately visible to the
-- existing HA worker and retries retain the original event identity.
CREATE UNIQUE INDEX IF NOT EXISTS idx_webhook_jobs_event_hook
    ON async_jobs ((payload->>'eventId'), (payload->>'webhookId'))
    WHERE kind = 'webhook_delivery' AND payload ? 'eventId';

ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS event_id uuid;
ALTER TABLE repositories ADD COLUMN IF NOT EXISTS retention_revision bigint NOT NULL DEFAULT 0;

-- A publication batch or deletion batch advances each affected repository
-- once. Download counters and proxy freshness touches do not affect planning.
CREATE OR REPLACE FUNCTION arka_advance_retention_revision()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        UPDATE repositories SET retention_revision = retention_revision + 1
        WHERE id IN (
            SELECT n.repo_id FROM changed_assets n JOIN previous_assets o USING (id)
            WHERE (n.repo_id, n.path, n.blob_id, n.size_bytes, n.updated_at)
                  IS DISTINCT FROM (o.repo_id, o.path, o.blob_id, o.size_bytes, o.updated_at)
            UNION ALL
            SELECT o.repo_id FROM changed_assets n JOIN previous_assets o USING (id)
            WHERE n.repo_id <> o.repo_id
        );
    ELSE
        UPDATE repositories SET retention_revision = retention_revision + 1
        WHERE id IN (SELECT repo_id FROM changed_assets);
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER assets_retention_revision_insert AFTER INSERT ON assets
    REFERENCING NEW TABLE AS changed_assets FOR EACH STATEMENT EXECUTE FUNCTION arka_advance_retention_revision();
CREATE OR REPLACE TRIGGER assets_retention_revision_delete AFTER DELETE ON assets
    REFERENCING OLD TABLE AS changed_assets FOR EACH STATEMENT EXECUTE FUNCTION arka_advance_retention_revision();
CREATE OR REPLACE TRIGGER assets_retention_revision_update AFTER UPDATE ON assets
    REFERENCING OLD TABLE AS previous_assets NEW TABLE AS changed_assets
    FOR EACH STATEMENT EXECUTE FUNCTION arka_advance_retention_revision();

CREATE OR REPLACE FUNCTION arka_enqueue_webhook_event(event_id uuid, action text, actor text, event_body jsonb)
RETURNS void LANGUAGE sql SET search_path FROM CURRENT AS $$
    INSERT INTO async_jobs (id, kind, status, payload, created_by)
    SELECT gen_random_uuid(), 'webhook_delivery', 'queued',
        jsonb_build_object('eventId', $1, 'webhookId', w.id, 'eventAction', $2, 'payload', $4),
        coalesce(nullif($3, ''), 'system')
    FROM webhooks w
    WHERE w.enabled AND EXISTS (
        SELECT 1 FROM unnest(w.events) AS p(raw)
        CROSS JOIN LATERAL (SELECT regexp_replace(p.raw, '^[[:space:]]+|[[:space:]]+$', '', 'g') AS pattern) m
        WHERE m.pattern IN ('*', $2) OR
            (right(m.pattern, 2) = '.*' AND starts_with($2, left(m.pattern, -1)))
    )
    ON CONFLICT ((payload->>'eventId'), (payload->>'webhookId'))
        WHERE kind = 'webhook_delivery' AND payload ? 'eventId' DO NOTHING
$$;

CREATE OR REPLACE FUNCTION arka_asset_publication_outbox()
RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    repo_format text;
    event_actor text;
BEGIN
    -- Avoid building an event for every imported asset on instances without hooks.
    IF NOT EXISTS (SELECT 1 FROM webhooks WHERE enabled) THEN
        RETURN NULL;
    END IF;

    SELECT format INTO repo_format FROM repositories WHERE id = NEW.repo_id;
    event_actor := coalesce(nullif(current_setting('arka.event_actor', true), ''), NEW.uploader);
    PERFORM arka_enqueue_webhook_event(gen_random_uuid(), 'asset.published', event_actor,
        jsonb_strip_nulls(jsonb_build_object(
            'action', 'asset.published', 'actor', event_actor, 'resourceType', 'asset',
            'resourceId', NEW.id, 'outcome', 'success', 'occurredAt', clock_timestamp(),
            'requestId', nullif(current_setting('arka.event_request_id', true), ''),
            'detail', jsonb_build_object('repoId', NEW.repo_id, 'assetId', NEW.id,
                'path', NEW.path, 'sha256', NEW.sha256, 'format', repo_format,
                'isProxyCache', NEW.origin = 'proxy_cache')
        )));
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER assets_publication_outbox
    AFTER INSERT OR UPDATE OF updated_at ON assets
    FOR EACH ROW EXECUTE FUNCTION arka_asset_publication_outbox();
