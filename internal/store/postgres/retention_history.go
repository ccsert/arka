package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const historyFilter = ` FROM retention_run_plans WHERE repo_id=$1 AND recorded_at>=now()-interval '720 hours'`

func (s *Store) RetentionHistory(ctx context.Context, id domain.RepoID, limit, offset int, recoverableOnly bool) ([]domain.RetentionHistoryEntry, int64, error) {
	filter := historyFilter
	if recoverableOnly {
		filter += " AND recover_until>now() AND restored_at IS NULL"
	}
	var total int64
	items := []domain.RetentionHistoryEntry{}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		if err := db.QueryRow(ctx, "SELECT count(*)"+filter, id).Scan(&total); err != nil {
			return domain.Internal("count retention history", err)
		}
		rows, err := db.Query(ctx, `SELECT id,actor_id,recorded_at,policy_updated_at,coalesce(manual_target,''),coalesce((result->>'NamedReferences')::boolean,false),
 COALESCE(result->>'BlockedBy',''),(result->>'DeletedAssets')::bigint,
 (result->>'ReclaimedBytes')::bigint,COALESCE((result->>'RepositoryFiles')::bigint,0),
 recover_until,restored_at,NULLIF(result->'Limit','null'::jsonb),result->'Versions',result->'Inventory'`+filter+" ORDER BY recorded_at DESC,id DESC LIMIT $2 OFFSET $3", id, limit, offset)
		if err != nil {
			return domain.Internal("list retention history", err)
		}
		defer rows.Close()
		for rows.Next() {
			var item domain.RetentionHistoryEntry
			var limits []byte
			if err := rows.Scan(&item.ID, &item.ActorID, &item.RecordedAt, &item.PolicyUpdatedAt, &item.ManualTarget, &item.NamedReferences, &item.BlockedBy, &item.Files, &item.Bytes, &item.RepositoryFiles, &item.RecoverUntil, &item.RestoredAt, &limits, &item.Versions, &item.Inventory); err != nil {
				return domain.Internal("read retention history", err)
			}
			if limits != nil {
				if err := json.Unmarshal(limits, &item.Limit); err != nil {
					return domain.Internal("read retention limits", err)
				}
			}
			items = append(items, item)
		}
		return rows.Err()
	})
	return items, total, err
}

func (s *Store) RetentionHistoryItems(ctx context.Context, id domain.RepoID, plan domain.RetentionPlanID, limit, offset int) ([]domain.RetentionCandidate, int64, error) {
	var raw []byte
	var total int64
	err := s.pool.QueryRow(ctx, `WITH receipt AS (SELECT coalesce(nullif(result->'Candidates','null'::jsonb),'[]'::jsonb) AS paths`+historyFilter+` AND id=$2)
 SELECT jsonb_array_length(paths),coalesce((SELECT jsonb_agg(item) FROM (
 SELECT item FROM jsonb_array_elements(paths) item LIMIT $3 OFFSET $4) page),'[]'::jsonb) FROM receipt`, id, plan, limit, offset).Scan(&total, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, domain.NotFound("retention receipt not found")
	}
	if err != nil {
		return nil, 0, domain.Internal("read retention history details", err)
	}
	var items []domain.RetentionCandidate
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, 0, domain.Internal("decode retention history", err)
	}
	return items, total, nil
}

// Group by execution time. A restore reverses its original batch, even if
// the restore happened outside the selected execution window. The totals
// row survives an empty page and shares the statement snapshot with it.
func (s *Store) RetentionOverview(ctx context.Context, days, limit, offset int) (domain.RetentionOverview, error) {
	var out domain.RetentionOverview
	rows, err := s.pool.Query(ctx, `WITH receipts AS (
 SELECT repo_id,restored_at,
 coalesce(blocked,coalesce(result->>'BlockedBy','')<>'') AS stopped,
 coalesce(removed_files,(result->>'DeletedAssets')::bigint) AS files,
 coalesce(removed_bytes,(result->>'ReclaimedBytes')::bigint) AS bytes
 FROM retention_run_plans WHERE manual_target IS NULL AND recorded_at >= now()-$1::int*interval '24 hours'
 ), grouped AS (
 SELECT repo_id,count(*) FILTER (WHERE NOT stopped) AS completed,count(*) FILTER (WHERE stopped) AS blocked,
 coalesce(sum(files) FILTER (WHERE NOT stopped),0)::bigint AS removed_files,
 coalesce(sum(bytes) FILTER (WHERE NOT stopped),0)::bigint AS removed_bytes,
 coalesce(sum(files) FILTER (WHERE NOT stopped AND restored_at IS NOT NULL),0)::bigint AS restored_files,
 coalesce(sum(bytes) FILTER (WHERE NOT stopped AND restored_at IS NOT NULL),0)::bigint AS restored_bytes
 FROM receipts GROUP BY repo_id
 ), page AS (
 SELECT g.*,r.name FROM grouped g JOIN repositories r ON g.repo_id=r.id
 ORDER BY removed_bytes-restored_bytes DESC,r.name,g.repo_id LIMIT $2 OFFSET $3
 )
 SELECT * FROM (SELECT count(*) AS total,NULL::uuid AS repo_id,'' AS name,coalesce(sum(completed),0),coalesce(sum(blocked),0),
 coalesce(sum(removed_files),0),coalesce(sum(removed_bytes),0) AS removed_bytes,coalesce(sum(restored_files),0),coalesce(sum(restored_bytes),0) AS restored_bytes
 FROM grouped
 UNION ALL
 SELECT NULL,repo_id,name,completed,blocked,removed_files,removed_bytes,restored_files,restored_bytes FROM page) results
 ORDER BY total NULLS LAST, removed_bytes-restored_bytes DESC,name,repo_id`, days, limit, offset)
	if err != nil {
		return out, domain.Internal("read retention overview", err)
	}
	defer rows.Close()
	for rows.Next() {
		var row domain.RepositoryRetentionTotals
		v := &row.Totals
		var total *int64
		var repo *domain.RepoID
		if err := rows.Scan(&total, &repo, &row.Name, &v.Completed, &v.Blocked, &v.RemovedFiles, &v.RemovedBytes, &v.RestoredFiles, &v.RestoredBytes); err != nil {
			return out, domain.Internal("decode retention overview", err)
		}
		if total != nil {
			out.Total = *total
			out.Totals = *v
		} else {
			row.RepoID = *repo
			out.Items = append(out.Items, row)
		}
	}
	return out, rows.Err()
}
