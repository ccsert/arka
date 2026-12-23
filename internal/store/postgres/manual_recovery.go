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
 'NamedReferences',$4::boolean,'Candidates',jsonb_agg(jsonb_build_object('Path',path) ORDER BY path))
 FROM retention_recovery_files WHERE plan_id=$1 AND repo_id=$2)
 WHERE id=$1 AND repo_id=$2 AND result IS NULL AND recover_until>clock_timestamp()`, plan.ID, d.RepoID, d.Target, d.NamedReferences)
	if err != nil {
		return domain.Internal("record manual deletion", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.Conflict("manual recovery receipt unavailable")
	}
	return nil
}

// Unexpired file holds remain roots even after recovery has been disabled
// for future deletions. Only a driver knows which stored paths contain edges.
func (s *Store) RecoveryRoots(ctx context.Context, repo domain.RepoID, prefix string) ([]domain.Asset, error) {
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT DISTINCT f.path,b.id,b.sha256,b.size_bytes,coalesce(b.storage_key,'')
 FROM retention_recovery_files f JOIN retention_run_plans p ON p.id=f.plan_id AND p.repo_id=f.repo_id
 JOIN blobs b ON b.id=f.blob_id
 WHERE f.repo_id=$1 AND starts_with(f.path,$2) AND p.restored_at IS NULL AND p.recover_until>now()`, repo, prefix)
	if err != nil {
		return nil, domain.Internal("list protected dependencies", err)
	}
	result, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) {
		a := domain.Asset{RepoID: repo}
		err := row.Scan(&a.Path, &a.BlobID, &a.SHA256, &a.SizeBytes, &a.StorageKey)
		return a, err
	})
	if err != nil {
		return nil, domain.Internal("read protected dependencies", err)
	}
	return result, nil
}
