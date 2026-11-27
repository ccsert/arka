-- scenario job_claim_candidate
SELECT id FROM async_jobs
WHERE (status='queued' AND run_after<=now())
   OR (status='running' AND lease_until IS NOT NULL AND lease_until<now())
ORDER BY run_after,created_at,id LIMIT 1;

-- scenario migration_active
SELECT EXISTS (SELECT FROM async_jobs WHERE kind='migration_sync'
  AND status IN ('queued','running') AND payload->>'migrationJobId'=md5('migration')::uuid::text);

-- scenario migration_missing
SELECT EXISTS (SELECT FROM async_jobs WHERE kind='migration_sync'
  AND status IN ('queued','running') AND payload->>'migrationJobId'=md5('missing')::uuid::text);
