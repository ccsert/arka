ALTER TABLE webhooks
    ADD COLUMN IF NOT EXISTS repository_ids UUID[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS formats TEXT[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS headers TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS target_version BIGINT NOT NULL DEFAULT 1;

ALTER TABLE webhook_deliveries
    ADD COLUMN IF NOT EXISTS target_version BIGINT NOT NULL DEFAULT 1;

CREATE OR REPLACE FUNCTION arka_enqueue_webhook_event(event_id uuid, action text, actor text, event_body jsonb)
RETURNS void LANGUAGE sql SET search_path FROM CURRENT AS $$
    INSERT INTO async_jobs (id, kind, status, payload, created_by)
    SELECT gen_random_uuid(), 'webhook_delivery', 'queued',
        jsonb_build_object('eventId', $1, 'webhookId', w.id, 'eventAction', $2, 'payload', $4, 'targetVersion', w.target_version),
        coalesce(nullif($3, ''), 'system')
    FROM webhooks w
    WHERE w.enabled AND EXISTS (
        SELECT 1 FROM unnest(w.events) AS p(raw)
        CROSS JOIN LATERAL (
            SELECT btrim(p.raw, U&'\0009\000A\000B\000C\000D\0020\0085\00A0\1680\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A\2028\2029\202F\205F\3000') AS pattern
        ) m
        WHERE m.pattern IN ('*', $2) OR
            (right(m.pattern, 2) = '.*' AND starts_with($2, left(m.pattern, -1)))
    )
    AND (cardinality(w.repository_ids) = 0 OR EXISTS (
        SELECT 1 FROM unnest(w.repository_ids) AS ids(id)
        WHERE (jsonb_typeof($4->'repositoryId') = 'string' AND ids.id::text = lower($4->>'repositoryId')) OR EXISTS (
            SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof($4->'repositoryIds') = 'array'
                THEN $4->'repositoryIds' ELSE '[]'::jsonb END) AS r(value)
            WHERE jsonb_typeof(r.value) = 'string' AND ids.id::text = lower(r.value #>> '{}')
        )
    ))
    AND (cardinality(w.formats) = 0 OR EXISTS (
        SELECT 1 FROM unnest(w.formats) AS f(name)
        WHERE (jsonb_typeof($4->'format') = 'string' AND f.name = lower($4->>'format')) OR EXISTS (
            SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof($4->'formats') = 'array'
                THEN $4->'formats' ELSE '[]'::jsonb END) AS candidate(value)
            WHERE jsonb_typeof(candidate.value) = 'string' AND f.name = lower(candidate.value #>> '{}')
        )
    ))
    ON CONFLICT ((payload->>'eventId'), (payload->>'webhookId'))
        WHERE kind = 'webhook_delivery' AND payload ? 'eventId' DO NOTHING
$$;
