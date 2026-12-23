package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// Use the committed receipt for logical totals so a path match never narrows
// a batch or requires a blob lookup per file. Older and manual receipts store
// these counters only in result. Count a blob
// once across all matching holds, before pagination. A live reference in any
// repository keeps it in the shared bucket. Neither bucket measures GC output.
const recoveryBinSQL = `WITH active AS (
 SELECT p.id,p.repo_id,r.name,r.format,p.recorded_at,p.recover_until,coalesce(p.manual_target,'') AS target,
 coalesce(p.removed_files,(p.result->>'DeletedAssets')::bigint) AS files,
 coalesce(p.removed_bytes,(p.result->>'ReclaimedBytes')::bigint) AS bytes,
 CASE WHEN p.manual_target IS NULL THEN
    CASE WHEN p.actor_id='00000000-0000-0000-0000-000000000000' THEN 'scheduled' ELSE 'manual' END
 WHEN (p.result->>'NamedReferences')::boolean THEN 'tags'
 WHEN right(p.manual_target,1)='/' THEN 'directory' ELSE 'file' END AS source
 FROM retention_run_plans p JOIN repositories r ON r.id=p.repo_id
 WHERE p.recover_until>now() AND p.restored_at IS NULL AND p.recorded_at>=now()-interval '30 days'
 AND ($1::uuid IS NULL OR p.repo_id=$1)
 AND ($2::int=0 OR p.recover_until<=now()+$2::int*interval '1 hour')
), batches AS (
 SELECT a.*,coalesce(m.matched,'') AS matched
 FROM active a LEFT JOIN LATERAL (
   SELECT f.path AS matched FROM retention_recovery_files f
   WHERE $3::text<>'' AND f.plan_id=a.id AND f.repo_id=a.repo_id AND strpos(lower(f.path),lower($3))>0
   ORDER BY f.path LIMIT 1
 ) m ON true
 WHERE ($4::text='' OR a.source=$4) AND a.files>0
 AND ($3='' OR m.matched IS NOT NULL OR strpos(lower(a.name),lower($3))>0
   OR strpos(lower(a.target),lower($3))>0 OR strpos(a.id::text,lower($3))>0)
), objects AS (
 SELECT b.size_bytes,EXISTS(SELECT 1 FROM assets WHERE blob_id=b.id) AS shared
 FROM (SELECT DISTINCT f.blob_id FROM batches a JOIN retention_recovery_files f
 ON f.plan_id=a.id AND f.repo_id=a.repo_id) refs JOIN blobs b ON b.id=refs.blob_id
), storage AS (
 SELECT coalesce(sum(size_bytes) FILTER (WHERE NOT shared),0)::bigint AS held,
 coalesce(sum(size_bytes) FILTER (WHERE shared),0)::bigint AS shared FROM objects
), totals AS (
 SELECT count(*) AS total,count(*) FILTER (WHERE recover_until<=now()+interval '24 hours') AS expiring,
 coalesce(sum(files),0)::bigint AS files,coalesce(sum(bytes),0)::bigint AS bytes FROM batches
), page AS (
 SELECT * FROM batches ORDER BY recover_until,id LIMIT $5 OFFSET $6
)
SELECT t.total,t.expiring,t.files,t.bytes,s.held,s.shared,p.id,p.repo_id,
 coalesce(p.name,''),coalesce(p.format,''),coalesce(p.source,''),coalesce(p.target,''),coalesce(p.matched,''),
 coalesce(p.recorded_at,now()),coalesce(p.recover_until,now()),coalesce(p.files,0),coalesce(p.bytes,0)
FROM totals t CROSS JOIN storage s LEFT JOIN page p ON true ORDER BY p.recover_until,p.id`

func (s *Store) ListRecoveryBatches(ctx context.Context, f domain.RecoveryFilter) (domain.RecoveryPage, error) {
	var out domain.RecoveryPage
	rows, err := s.readQueries(ctx).Query(ctx, recoveryBinSQL, f.RepoID, f.ExpiresWithinHours, f.Query, f.Source, f.Limit, f.Offset)
	if err != nil {
		return out, domain.Internal("list recovery batches", err)
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.RecoveryEntry
		var plan *domain.RetentionPlanID
		var repo *domain.RepoID
		if err := rows.Scan(&out.Total, &out.Expiring, &out.Files, &out.LogicalBytes, &out.HeldBytes, &out.SharedBytes,
			&plan, &repo, &item.Name, &item.Format, &item.Source, &item.Target, &item.MatchedPath, &item.RecordedAt, &item.RecoverUntil, &item.Files, &item.LogicalBytes); err != nil {
			return out, domain.Internal("read recovery batch", err)
		}
		if plan != nil {
			item.PlanID, item.RepoID = *plan, *repo
			out.Items = append(out.Items, item)
		}
	}
	return out, rows.Err()
}
