-- scenario assets_shallow
SELECT a.* FROM assets a WHERE repo_id={{hot}} AND path LIKE '%'
ORDER BY path LIMIT 50;

-- scenario assets_deep_offset
SELECT a.* FROM assets a WHERE repo_id={{hot}} AND path LIKE '%'
ORDER BY path LIMIT 50 OFFSET 200000;

-- scenario assets_deep_keyset
SELECT a.* FROM assets a WHERE repo_id={{hot}} AND path LIKE '%' AND path>{{asset_cursor}}
ORDER BY path LIMIT 50;

-- scenario artifact_fanout
SELECT a.* FROM assets a WHERE repo_id={{hot}} AND artifact_id=md5('a/0/fanout')::uuid
ORDER BY path LIMIT 50;

-- scenario tree_hot_root
WITH candidates AS (
    SELECT path,substring(path FROM 1) AS remainder FROM assets WHERE repo_id={{hot}} AND path LIKE '%'
), children AS (
    SELECT (CASE WHEN strpos(remainder,'/')>0 THEN 'd:'||split_part(remainder,'/',1)
                 ELSE 'f:'||remainder END) COLLATE "C" AS key FROM candidates
    WHERE remainder<>'' AND left(remainder,1)<>'/'
), grouped AS (
    SELECT key,count(*) AS item_count FROM children GROUP BY key
), totals AS (SELECT count(*) AS total FROM grouped),
page AS (SELECT key,item_count FROM grouped WHERE key>'' ORDER BY key LIMIT 201)
SELECT coalesce(page.key,''),coalesce(page.item_count,0),totals.total
FROM totals LEFT JOIN page ON true ORDER BY page.key;
