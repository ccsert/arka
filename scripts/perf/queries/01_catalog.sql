-- scenario repo_stats_per_repo
-- One correlated aggregation per repository. The HTTP workload includes the 1,001 round trips.
SELECT r.id,s.assets,s.used_bytes
FROM repositories r CROSS JOIN LATERAL (
    SELECT count(*) AS assets,coalesce(sum(size_bytes),0) AS used_bytes
    FROM assets WHERE repo_id=r.id
) s ORDER BY r.name;

-- scenario repo_stats_grouped
SELECT r.id,coalesce(s.assets,0),coalesce(s.used_bytes,0)
FROM repositories r LEFT JOIN (
    SELECT repo_id,count(*) AS assets,sum(size_bytes) AS used_bytes
    FROM assets GROUP BY repo_id
) s ON s.repo_id=r.id ORDER BY r.name;

-- scenario quota_hot_sum
SELECT coalesce(sum(size_bytes),0)+4096 FROM assets
WHERE repo_id={{hot}} AND path<>'packages/01/00000001.bin';

-- scenario quota_hot_delta_model
-- Same overwrite projection as SUM. Reference counter is only populated at seed time.
SELECT u.used_bytes-coalesce(a.size_bytes,0)+4096
FROM perf_fixture.usage_reference u LEFT JOIN assets a
ON a.repo_id=u.repo_id AND a.path='packages/01/00000001.bin' WHERE u.repo_id={{hot}};
