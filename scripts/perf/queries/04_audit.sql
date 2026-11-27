-- scenario audit_rare_count
SELECT count(*) FROM audit_events WHERE {{audit_keyword}};

-- scenario audit_rare_page
SELECT {{audit_columns}} FROM audit_events WHERE {{audit_keyword}}
ORDER BY created_at DESC,id DESC LIMIT 50;

-- scenario audit_filtered
SELECT {{audit_columns}} FROM audit_events WHERE lower(outcome)='success'
AND actor ILIKE '%actor-17%' AND action ILIKE '%asset%'
AND created_at>='2026-06-01T00:00Z' AND created_at<'2026-06-08T00:00Z'
ORDER BY created_at DESC,id DESC LIMIT 50;

-- scenario audit_deep_offset
SELECT {{audit_columns}} FROM audit_events ORDER BY created_at DESC,id DESC LIMIT 50 OFFSET 10000;

-- scenario audit_deep_keyset
SELECT {{audit_columns}} FROM audit_events WHERE (created_at,id)<({{audit_time}},{{audit_id}})
ORDER BY created_at DESC,id DESC LIMIT 50;
