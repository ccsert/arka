\set ON_ERROR_STOP on
\timing on
DO $guard$ BEGIN
    IF current_database() <> 'arka_perf_bench' THEN
        RAISE EXCEPTION 'seed requires arka_perf_bench';
    END IF;
END $guard$;
SET search_path TO public;
SET timezone TO 'UTC';
SELECT pg_advisory_lock(57101001);
CREATE SCHEMA IF NOT EXISTS perf_fixture;
CREATE TABLE IF NOT EXISTS perf_fixture.snapshot (
    version text PRIMARY KEY,
    started_at timestamptz NOT NULL,
    ready_at timestamptz
);
SELECT EXISTS (SELECT FROM perf_fixture.snapshot WHERE version='hot-1m-v1') AS seeded \gset
\if :seeded
    \echo Reusing hot-1m-v1 fixture
\else
BEGIN;
DO $empty$ BEGIN
    IF EXISTS (SELECT FROM repositories) OR EXISTS (SELECT FROM assets)
       OR EXISTS (SELECT FROM audit_events) OR EXISTS (SELECT FROM async_jobs) THEN
        RAISE EXCEPTION 'target already contains data; rebuild the disposable database explicitly';
    END IF;
END $empty$;
INSERT INTO perf_fixture.snapshot VALUES ('hot-1m-v1',clock_timestamp(),NULL);
\set epoch '2026-01-01T00:00:00Z'
INSERT INTO storage_pools(id,name,driver,created_at,updated_at)
VALUES (md5('perf-pool')::uuid,'perf-fixture','fs',:'epoch',:'epoch');
INSERT INTO users(id,username,role,password_hash,created_at,updated_at)
VALUES (md5('perf-admin')::uuid,'perf-admin','admin','!',:'epoch',:'epoch');
INSERT INTO repositories(id,name,format,repo_type,pool_id,quota_bytes,created_at,updated_at)
SELECT md5('r'||n)::uuid,'perf-r'||lpad(n::text,4,'0'),'raw','hosted',
       md5('perf-pool')::uuid,CASE WHEN n=0 THEN 20000000000 ELSE 0 END,
       :'epoch',:'epoch' FROM generate_series(0,999) n;

CREATE TEMP TABLE seed_paths ON COMMIT DROP AS
WITH distribution AS (
    SELECT n, CASE WHEN n<=250000 THEN 0 ELSE 1+(n-250001)%999 END AS r,
           (n-1)%100000 AS b FROM generate_series(1,1000000) n
)
SELECT n,r,b, CASE WHEN n<=2000 THEN 'fanout' ELSE 'a'||((n-1)/5) END AS k,
       (CASE WHEN n%10000=0 THEN 'rare-key/' ELSE 'packages/' END) ||
       lpad((n%100)::text,2,'0')||'/'||lpad(n::text,8,'0')||'.bin' AS path
FROM distribution;
INSERT INTO blobs(id,pool_id,sha256,sha1,md5,size_bytes,created_at)
SELECT md5('b'||b)::uuid,md5('perf-pool')::uuid,
       encode(sha256(convert_to(b::text,'UTF8')),'hex'),repeat('a',40),md5(b::text),
       1024+b,:'epoch' FROM generate_series(0,99999) b;
INSERT INTO artifacts(id,repo_id,namespace,name,version,created_at,updated_at)
SELECT md5('a/'||r||'/'||k)::uuid,md5('r'||r)::uuid,'perf',k,'1',:'epoch',:'epoch'
FROM (SELECT DISTINCT r,k FROM seed_paths) pairs ORDER BY r,k COLLATE "C";
INSERT INTO assets(id,repo_id,artifact_id,blob_id,path,size_bytes,sha256,sha1,md5,created_at,updated_at)
SELECT md5('s'||s.n)::uuid,md5('r'||s.r)::uuid,md5('a/'||s.r||'/'||s.k)::uuid,
       b.id,s.path,b.size_bytes,b.sha256,b.sha1,b.md5,:'epoch',:'epoch'
FROM seed_paths s JOIN blobs b ON b.id=md5('b'||s.b)::uuid ORDER BY s.n;
INSERT INTO audit_events(id,actor,action,resource_type,resource_id,outcome,created_at)
SELECT md5('audit'||n)::uuid,'actor-'||(n%1000),
       CASE WHEN n%10000=0 THEN 'rare.audit' ELSE 'asset.published' END,'asset',n::text,
       CASE WHEN n%100=0 THEN 'failure' ELSE 'success' END,
       :'epoch'::timestamptz + (n/4)*interval '1 minute'
FROM generate_series(1,1000000) n;
INSERT INTO async_jobs(id,kind,status,run_after,created_at,updated_at)
SELECT md5('job'||n)::uuid,'blob_gc','succeeded',t,t,t
FROM (SELECT n,:'epoch'::timestamptz+n*interval '1 second' AS t FROM generate_series(1,1000000) n) jobs;
-- Infinite future keeps the delayed case stable when a snapshot ages.
INSERT INTO async_jobs(id,kind,status,run_after,lease_until,created_at,updated_at,payload)
VALUES (md5('ready')::uuid,'blob_gc','queued',:'epoch',NULL,:'epoch',:'epoch','{}'),
       (md5('delayed')::uuid,'migration_sync','queued','infinity',NULL,:'epoch',:'epoch',
        jsonb_build_object('migrationJobId',md5('migration')::uuid)),
       (md5('expired')::uuid,'blob_gc','running',:'epoch'::timestamptz-interval '1 minute',
        :'epoch',:'epoch',:'epoch','{}');
-- Read-only simulation of a maintained quota counter, available on both schemas.
CREATE TABLE perf_fixture.usage_reference AS
SELECT repo_id,count(*) AS assets,sum(size_bytes)::bigint AS used_bytes FROM assets GROUP BY repo_id;
ALTER TABLE perf_fixture.usage_reference ADD PRIMARY KEY (repo_id);
COMMIT;
\endif
SELECT EXISTS (SELECT FROM perf_fixture.snapshot WHERE ready_at IS NULL) AS needs_vacuum \gset
\if :needs_vacuum
VACUUM (ANALYZE, PARALLEL 0);
UPDATE perf_fixture.snapshot SET ready_at=clock_timestamp() WHERE ready_at IS NULL;
\endif
SELECT version,ready_at-started_at AS seed_elapsed FROM perf_fixture.snapshot;
SELECT relname,n_live_tup AS estimated_rows,pg_relation_size(relid) AS heap_bytes,
       pg_indexes_size(relid) AS index_bytes
FROM pg_stat_user_tables WHERE schemaname='public' ORDER BY pg_total_relation_size(relid) DESC LIMIT 8;
SELECT pg_advisory_unlock(57101001);
