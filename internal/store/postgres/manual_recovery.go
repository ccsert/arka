package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.ManualRecoveryStore = (*Store)(nil)

func (s *Store) ManualRecoveryDays(ctx context.Context, repo domain.RepoID) (int, error) {
	var days int
	err := s.readQueries(ctx).QueryRow(ctx, "SELECT recovery_days FROM retention_policies WHERE repo_id=$1", repo).Scan(&days)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, domain.Internal("read recovery period", err)
	}
	return days, nil
}

// Store a terminal receipt without touching last_run_at, schedule claims or
// retention usage. The same FK holds, expiry, GC and restore rules apply.
func (s *Store) HoldManualDeletion(ctx context.Context, d spi.ManualDeletion) error {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s || p.repo != d.RepoID || d.ActorID.IsZero() || d.Target == "" || len(d.IDs) == 0 || d.Days < 1 || d.Days > 30 {
		return domain.InvalidState("invalid manual recovery publication")
	}
	plan := domain.RetentionRunPlan{ID: domain.NewRetentionPlanID(), RepoID: d.RepoID, ActorID: d.ActorID, Fingerprint: []byte{}}
	err := p.tx.QueryRow(ctx, `SELECT p.id,p.updated_at,r.retention_revision,clock_timestamp()
 FROM retention_policies p JOIN repositories r ON r.id=p.repo_id
 WHERE p.repo_id=$1 AND p.recovery_days=$2 FOR SHARE OF p`, d.RepoID, d.Days).Scan(&plan.PolicyID, &plan.PolicyUpdatedAt, &plan.Revision, &plan.EvaluatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Conflict("recovery settings changed; preview again")
	}
	if err != nil {
		return domain.Internal("lock manual recovery settings", err)
	}
	plan.ExpiresAt = plan.EvaluatedAt.Add(15 * time.Minute)
	if err := saveRetentionPlan(ctx, p.tx, plan); err != nil {
		return err
	}
	if err := s.holdRecoveryIDs(ctx, plan, d.IDs, d.Days); err != nil {
		return err
	}
	tag, err := p.tx.Exec(ctx, `UPDATE retention_run_plans SET manual_target=$3,recorded_at=clock_timestamp(),
 result=(SELECT jsonb_build_object('DeletedAssets',count(*),'ReclaimedBytes',sum((snapshot->>'size_bytes')::bigint),
 'Candidates',jsonb_agg(jsonb_build_object('Path',path) ORDER BY path))
 FROM retention_recovery_files WHERE plan_id=$1 AND repo_id=$2)
 WHERE id=$1 AND repo_id=$2 AND result IS NULL AND recover_until>clock_timestamp()`, plan.ID, d.RepoID, d.Target)
	if err != nil {
		return domain.Internal("record manual deletion", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("manual recovery receipt unavailable")
	}
	return nil
}
