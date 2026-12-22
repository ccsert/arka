package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.RetentionPlanStore = (*Store)(nil)

func (s *Store) SaveRetentionPlan(ctx context.Context, plan domain.RetentionRunPlan) error {
	// Keep completed receipts available for one day to make lost responses retryable.
	tag, err := s.pool.Exec(ctx, `WITH expired AS (
 DELETE FROM retention_run_plans WHERE id IN (
 SELECT id FROM retention_run_plans WHERE expires_at < now()-interval '1 day'
 ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED))
 INSERT INTO retention_run_plans (id,repo_id,actor_id,policy_id,policy_updated_at,revision,fingerprint,evaluated_at,expires_at)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT (id) DO NOTHING`,
		plan.ID, plan.RepoID, plan.ActorID, plan.PolicyID, plan.PolicyUpdatedAt, plan.Revision, plan.Fingerprint, plan.EvaluatedAt, plan.ExpiresAt)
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
 FROM retention_run_plans WHERE id=$1 AND repo_id=$2 AND actor_id=$3`, id, repo, actor).Scan(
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
	tag, err := p.tx.Exec(ctx, `UPDATE retention_run_plans SET result=$4
 WHERE id=$1 AND repo_id=$2 AND actor_id=$3 AND result IS NULL AND expires_at>clock_timestamp()
 AND policy_id=$5 AND fingerprint=$6`, plan.ID, plan.RepoID, plan.ActorID, raw, plan.PolicyID, plan.Fingerprint)
	if err != nil {
		return domain.Internal("complete retention plan", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("retention plan expired or already executed")
	}
	tag, err = p.tx.Exec(ctx, `UPDATE retention_policies SET last_run_at=clock_timestamp()
 WHERE id=$1 AND repo_id=$2 AND updated_at=$3`, plan.PolicyID, plan.RepoID, plan.PolicyUpdatedAt)
	if err != nil {
		return domain.Internal("record retention run", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("retention policy changed; preview again")
	}
	return nil
}
