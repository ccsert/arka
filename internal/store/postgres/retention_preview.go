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

var _ spi.RetentionPreviewStore = (*Store)(nil)

// A single ordered SELECT is a consistent snapshot. Read just the columns
// needed by generic rules. The sort matches selectAssetCandidates, including
// bytewise path ordering for timestamp ties. Reserve capacity for heartbeats
// and progress writes as these cannot run on the streaming connection.
func (s *Store) StreamRetentionAssets(ctx context.Context, id domain.RepoID, mode string, visit func(domain.Asset, string) error) error {
	if cap(s.advisorySlots) == 0 {
		return domain.InvalidState("background preview requires at least two database connections")
	}
	select {
	case s.advisorySlots <- struct{}{}:
		defer func() { <-s.advisorySlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.streamRetentionRows(ctx, id, mode, visit)
}

// StreamBindingAssets uses the same transaction as the binding read. Taking
// a preview slot after acquiring that connection could starve progress writers.
func (s *Store) StreamBindingAssets(ctx context.Context, id domain.RepoID, mode string, visit func(domain.Asset, string) error) error {
	snap, ok := ctx.Value(snapshotKey{}).(readSnapshot)
	if !ok || snap.store != s {
		return domain.InvalidState("binding comparison requires a read snapshot")
	}
	return s.streamRetentionRows(ctx, id, mode, visit)
}

func (s *Store) streamRetentionRows(ctx context.Context, id domain.RepoID, mode string, visit func(domain.Asset, string) error) error {
	query := `SELECT path,size_bytes,created_at,updated_at,last_downloaded_at,role_override,'' FROM assets a WHERE repo_id=$1`
	args := []any{id}
	if mode != "" && mode != "off" {
		query = `WITH refs AS (` + buildReferences + `)
  SELECT a.path,a.size_bytes,a.created_at,a.updated_at,a.last_downloaded_at,a.role_override,coalesce(r.reason,'')
  FROM assets a LEFT JOIN refs r ON r.path=a.path AND r.sha256=a.sha256 WHERE a.repo_id=$1`
		args = append(args, mode)
	}
	rows, err := s.readQueries(ctx).Query(ctx, query+` ORDER BY updated_at DESC,created_at DESC,a.path COLLATE "C"`, args...)
	if err != nil {
		return domain.Internal("read retention assets", err)
	}
	defer rows.Close()
	for rows.Next() {
		a := domain.Asset{RepoID: id}
		var reason string
		if err := rows.Scan(&a.Path, &a.SizeBytes, &a.CreatedAt, &a.UpdatedAt, &a.LastDownloadedAt, &a.RoleOverride, &reason); err != nil {
			return domain.Internal("read retention asset", err)
		}
		if err := visit(a, reason); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Fence the progress update and candidate insert with the same job row lock.
// A reclaimed lease resets partial rows before the new attempt starts.
func (s *Store) WritePreviewBatch(ctx context.Context, id domain.AsyncJobID, progress spi.RetentionPreviewProgress, batch []spi.RetentionPreviewItem, reset bool) error {
	owner, attempt := spi.JobLeaseFromContext(ctx)
	if owner == "" || attempt < 1 || !progress.DryRun {
		return domain.Conflict("preview requires a worker lease")
	}
	// Never expose interim paths on running, canceled or failed jobs.
	progress.DeletedPaths = nil
	raw, err := json.Marshal(progress)
	if err != nil {
		return domain.Internal("encode preview progress", err)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE async_jobs SET result=$5::jsonb,updated_at=clock_timestamp()
   WHERE id=$1 AND repo_id=$2 AND kind='retention_run' AND payload->'dryRun'='true'::jsonb
   AND status='running' AND locked_by=$3 AND attempts=$4 AND lease_until>clock_timestamp()`, id, progress.RepoID, owner, attempt, raw)
		if err := jobWriteError(tag.RowsAffected(), err); err != nil {
			return err
		}
		if reset {
			if _, err := tx.Exec(ctx, "DELETE FROM retention_preview_items WHERE job_id=$1", id); err != nil {
				return domain.Internal("clear previous attempt", err)
			}
		}
		if len(batch) == 0 {
			return nil
		}
		start := progress.DeletedAssets - int64(len(batch))
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"retention_preview_items"}, []string{"job_id", "position", "path", "size_bytes", "policies", "rule_groups", "derived"},
			pgx.CopyFromSlice(len(batch), func(i int) ([]any, error) {
				item := batch[i]
				c := item.Candidate
				return []any{id.UUID, start + int64(i), c.Path, item.SizeBytes, c.Policies, c.RuleGroups, c.Derived}, nil
			}))
		if err != nil {
			return domain.Internal("save preview items", err)
		}
		return nil
	})
}

func (s *Store) PreviewItems(ctx context.Context, id domain.AsyncJobID, limit, offset int) ([]spi.RetentionPreviewItem, int64, error) {
	var total int64
	var items []spi.RetentionPreviewItem
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		var status string
		var expires *time.Time
		var current time.Time
		var raw []byte
		err := db.QueryRow(ctx, `SELECT status,completed_at+interval '168 hours',transaction_timestamp(),result FROM async_jobs
   WHERE id=$1 AND repo_id IS NOT NULL AND kind='retention_run' AND payload->'dryRun'='true'::jsonb`, id).Scan(&status, &expires, &current, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("retention preview not found")
		}
		if err != nil {
			return domain.Internal("read preview job", err)
		}
		if status != string(domain.JobStatusSucceeded) {
			return domain.Conflict("preview has not completed successfully")
		}
		var summary spi.RetentionPreviewProgress
		if expires == nil || !current.Before(*expires) || json.Unmarshal(raw, &summary) != nil || summary.Stage != "completed" || !summary.DryRun {
			return domain.NotFound("preview details unavailable or expired")
		}
		total = summary.DeletedAssets
		rows, err := db.Query(ctx, `SELECT path,size_bytes,policies,rule_groups,derived FROM retention_preview_items
    WHERE job_id=$1 AND position >= $2 ORDER BY position LIMIT $3`, id, offset, limit)
		if err != nil {
			return domain.Internal("read preview items", err)
		}
		items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (spi.RetentionPreviewItem, error) {
			var item spi.RetentionPreviewItem
			c := &item.Candidate
			err := row.Scan(&c.Path, &item.SizeBytes, &c.Policies, &c.RuleGroups, &c.Derived)
			return item, err
		})
		if err != nil {
			return domain.Internal("decode preview items", err)
		}
		if int64(len(items)) != min(int64(limit), max(0, total-int64(offset))) {
			return domain.InvalidState("incomplete preview details")
		}
		return nil
	})
	return items, total, err
}

func (s *Store) PruneRetentionPreviews(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `WITH expired AS (
  SELECT id FROM async_jobs j WHERE kind='retention_run' AND payload->'dryRun'='true'::jsonb
  AND (status IN ('failed','dead_letter','canceled') OR completed_at <= now()-interval '168 hours')
  AND EXISTS(SELECT 1 FROM retention_preview_items i WHERE i.job_id=j.id)
  ORDER BY completed_at LIMIT 50 FOR UPDATE SKIP LOCKED
 ) DELETE FROM retention_preview_items i USING expired e WHERE e.id=i.job_id`)
	if err != nil {
		return domain.Internal("prune retention previews", err)
	}
	return nil
}
