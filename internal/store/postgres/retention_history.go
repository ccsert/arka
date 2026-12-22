package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const historyFilter = ` FROM retention_run_plans WHERE repo_id=$1 AND recorded_at>=now()-interval '30 days'`

func (s *Store) RetentionHistory(ctx context.Context, id domain.RepoID, limit, offset int) ([]domain.RetentionHistoryEntry, int64, error) {
	var total int64
	items := []domain.RetentionHistoryEntry{}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		if err := db.QueryRow(ctx, "SELECT count(*)"+historyFilter, id).Scan(&total); err != nil {
			return domain.Internal("count retention history", err)
		}
		rows, err := db.Query(ctx, `SELECT id,actor_id,recorded_at,policy_updated_at,
 COALESCE(result->>'BlockedBy',''),(result->>'DeletedAssets')::bigint,
 (result->>'ReclaimedBytes')::bigint,COALESCE((result->>'RepositoryFiles')::bigint,0),
 recover_until,restored_at,NULLIF(result->'Limit','null'::jsonb),result->'Versions'`+historyFilter+" ORDER BY recorded_at DESC,id DESC LIMIT $2 OFFSET $3", id, limit, offset)
		if err != nil {
			return domain.Internal("list retention history", err)
		}
		defer rows.Close()
		for rows.Next() {
			var item domain.RetentionHistoryEntry
			var limits []byte
			if err := rows.Scan(&item.ID, &item.ActorID, &item.RecordedAt, &item.PolicyUpdatedAt, &item.BlockedBy, &item.Files, &item.Bytes, &item.RepositoryFiles, &item.RecoverUntil, &item.RestoredAt, &limits, &item.Versions); err != nil {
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
