package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.RetentionPlanStore = (*Store)(nil)

func (s *Store) SaveRetentionPlan(ctx context.Context, plan domain.RetentionRunPlan) error {
	// Blocked plans are terminal. A retry can never turn them into a delete.
	if plan.Result != nil && plan.Result.Limit != nil && plan.Result.Limit.PauseOnBlock {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			// Record and pause atomically. Never revoke a newer configuration or a later daily claim.
			tag, err := tx.Exec(ctx, `UPDATE retention_policies SET shared_job=NULL,shared_schedule=NULL,
 updated_at=greatest(clock_timestamp(),updated_at+interval '1 microsecond')
 WHERE id=$1 AND repo_id=$2 AND updated_at=$3 AND shared_job=$4 AND shared_schedule->'PauseOnBlock'='true'::jsonb`,
				plan.PolicyID, plan.RepoID, plan.PolicyUpdatedAt, plan.ID)
			if err != nil {
				return domain.Internal("pause blocked schedule", err)
			}
			if tag.RowsAffected() != 1 {
				return domain.Conflict("retention schedule changed before pause")
			}
			return saveRetentionPlan(ctx, tx, plan)
		})
	}
	return saveRetentionPlan(ctx, s.pool, plan)
}

func saveRetentionPlan(ctx context.Context, db rowExecer, plan domain.RetentionRunPlan) error {
	var blocked []byte
	if plan.Result != nil {
		if !plan.ActorID.IsZero() || !plan.Result.DryRun || plan.Result.BlockedBy == "" {
			return domain.InvalidState("invalid terminal retention plan")
		}
		var err error
		blocked, err = json.Marshal(plan.Result)
		if err != nil {
			return domain.Internal("encode blocked plan", err)
		}
	}
	tag, err := db.Exec(ctx, `WITH expired AS (
 DELETE FROM retention_run_plans WHERE id IN (
 SELECT id FROM retention_run_plans WHERE ((recorded_at IS NULL AND expires_at < now()-interval '1 day') OR recorded_at < now()-interval '720 hours')
 AND NOT EXISTS(SELECT 1 FROM retention_recovery_files f WHERE f.plan_id=retention_run_plans.id)
 ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED))
 INSERT INTO retention_run_plans (id,repo_id,actor_id,policy_id,policy_updated_at,revision,fingerprint,evaluated_at,expires_at,result,recorded_at,blocked)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,CASE WHEN $10::jsonb IS NOT NULL THEN clock_timestamp() END,CASE WHEN $10::jsonb IS NOT NULL THEN true END) ON CONFLICT (id) DO NOTHING`,
		plan.ID, plan.RepoID, plan.ActorID, plan.PolicyID, plan.PolicyUpdatedAt, plan.Revision, plan.Fingerprint, plan.EvaluatedAt, plan.ExpiresAt, blocked)
	if err != nil {
		return domain.Internal("save retention plan", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("retention plan already exists")
	}
	return nil
}

func (s *Store) LoadRetentionPlan(ctx context.Context, id domain.RetentionPlanID, repo domain.RepoID, actor domain.UserID) (domain.RetentionRunPlan, error) {
	plan := domain.RetentionRunPlan{ID: id, RepoID: repo, ActorID: actor}
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT policy_id,policy_updated_at,revision,fingerprint,evaluated_at,expires_at,result
 FROM retention_run_plans WHERE id=$1 AND repo_id=$2 AND actor_id=$3 AND manual_target IS NULL`, id, repo, actor).Scan(
		&plan.PolicyID, &plan.PolicyUpdatedAt, &plan.Revision, &plan.Fingerprint, &plan.EvaluatedAt, &plan.ExpiresAt, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return plan, domain.NotFound("retention plan not found")
	}
	if err != nil {
		return plan, domain.Internal("load retention plan", err)
	}
	if raw != nil {
		if err := json.Unmarshal(raw, &plan.Result); err != nil {
			return plan, domain.Internal("read retention receipt", err)
		}
	}
	return plan, nil
}

// CompleteRetentionPlan records the receipt in the same publication as the deletes
// and any metadata rewrites. A race or a failed rewrite rolls the entire batch back.
func (s *Store) CompleteRetentionPlan(ctx context.Context, plan domain.RetentionRunPlan, result domain.RetentionRunResult) error {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.repo != plan.RepoID || p.store != s {
		return domain.InvalidState("retention plan requires a publication transaction")
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return domain.Internal("encode retention receipt", err)
	}
	var recorded time.Time
	err = p.tx.QueryRow(ctx, `UPDATE retention_run_plans SET result=$4,recorded_at=clock_timestamp(),blocked=false,removed_files=$7,removed_bytes=$8
 WHERE id=$1 AND repo_id=$2 AND actor_id=$3 AND result IS NULL AND expires_at>clock_timestamp()
 AND policy_id=$5 AND fingerprint=$6 RETURNING recorded_at`, plan.ID, plan.RepoID, plan.ActorID, raw, plan.PolicyID, plan.Fingerprint, result.DeletedAssets, result.ReclaimedBytes).Scan(&recorded)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conflict("retention plan expired or already executed")
	}
	if err != nil {
		return domain.Internal("complete retention plan", err)
	}
	tag, err := p.tx.Exec(ctx, `UPDATE retention_policies SET last_run_at=clock_timestamp()
 WHERE id=$1 AND repo_id=$2 AND updated_at=$3`, plan.PolicyID, plan.RepoID, plan.PolicyUpdatedAt)
	if err != nil {
		return domain.Internal("record retention run", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("retention policy changed; preview again")
	}
	return recordRetentionUsage(ctx, p.tx, plan.RepoID, recorded, result.DeletedAssets, result.ReclaimedBytes, 0, 0)
}

func (s *Store) RetentionUsage(ctx context.Context, repo domain.RepoID) (files, bytes int64, err error) {
	err = s.readQueries(ctx).QueryRow(ctx, "SELECT asset_count,used_bytes FROM repositories WHERE id=$1", repo).Scan(&files, &bytes)
	if err != nil {
		return 0, 0, domain.Internal("read retention inventory", err)
	}
	return files, bytes, nil
}
