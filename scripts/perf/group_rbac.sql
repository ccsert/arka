\set ON_ERROR_STOP on
BEGIN;
DO $$ BEGIN
    IF current_database()<>'arka_perf_bench' THEN RAISE EXCEPTION 'requires arka_perf_bench'; END IF;
END $$;
\set epoch '2026-01-01T00:00Z'
INSERT INTO users(id,username,role,password_hash,created_at,updated_at)
VALUES (md5('perf-reader')::uuid,'perf-reader','member','!',:'epoch',:'epoch') ON CONFLICT DO NOTHING;
UPDATE repositories SET anonymous_read=true WHERE name='perf-r0002' AND NOT anonymous_read;
INSERT INTO repositories(id,name,format,repo_type,pool_id,created_at,updated_at)
SELECT md5('g'||n)::uuid,'perf-g'||lpad(n::text,3,'0'),'raw','group',md5('perf-pool')::uuid,:'epoch',:'epoch'
FROM generate_series(0,99) n ON CONFLICT DO NOTHING;
INSERT INTO group_members(group_id,member_id,position)
SELECT md5('g'||n)::uuid,md5('r'||(n*10+p))::uuid,p
FROM generate_series(0,99) n CROSS JOIN generate_series(0,9) p ON CONFLICT DO NOTHING;
INSERT INTO repository_grants(id,user_id,repo_id,permission,path_prefix,created_at)
VALUES (md5('perf-grant')::uuid,md5('perf-reader')::uuid,md5('r0')::uuid,'read','packages/01/',:'epoch')
ON CONFLICT DO NOTHING;
COMMIT;
