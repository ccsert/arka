package postgres

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

// Keep one observation per UTC day, updated hourly by the cluster lease
// holder. Sampling never resets the independent transactional event counters.
func (s *Store) SampleStorageUsage(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `WITH observed AS (
   SELECT p.id, COALESCE(b.bytes,0) registered, COALESCE(r.bytes,0) logical
   FROM storage_pools p
   LEFT JOIN (SELECT pool_id,sum(size_bytes) bytes FROM blobs GROUP BY pool_id) b ON b.pool_id=p.id
   LEFT JOIN (SELECT pool_id,sum(used_bytes) bytes FROM repositories GROUP BY pool_id) r ON r.pool_id=p.id
 ), expired AS (
   DELETE FROM storage_pool_daily WHERE day < (statement_timestamp() AT TIME ZONE 'UTC')::date - 29
 )
 INSERT INTO storage_pool_daily(pool_id,day,sampled_at,registered_bytes,logical_bytes)
 SELECT id,(statement_timestamp() AT TIME ZONE 'UTC')::date,statement_timestamp(),registered,logical
 FROM observed ORDER BY id
 ON CONFLICT(pool_id,day) DO UPDATE SET sampled_at=excluded.sampled_at,
 registered_bytes=excluded.registered_bytes,logical_bytes=excluded.logical_bytes
 WHERE storage_pool_daily.sampled_at IS NULL OR storage_pool_daily.sampled_at<excluded.sampled_at`)
	if err != nil {
		return domain.Internal("sample pool usage", err)
	}
	return nil
}

// Caller owns the publication transaction. Failing to commit a receipt or
// replaying it can never result in a second increment.
func recordRetentionUsage(ctx context.Context, tx pgx.Tx, repo domain.RepoID, at time.Time, removed, removedBytes, restored, restoredBytes int64) error {
	if removed == 0 && restored == 0 {
		return nil
	}
	tag, err := tx.Exec(ctx, `INSERT INTO storage_pool_daily(pool_id,day,removed_files,removed_bytes,restored_files,restored_bytes)
 SELECT pool_id,($2::timestamptz AT TIME ZONE 'UTC')::date,$3,$4,$5,$6 FROM repositories WHERE id=$1
 ON CONFLICT(pool_id,day) DO UPDATE SET
 removed_files=storage_pool_daily.removed_files+excluded.removed_files,
 removed_bytes=storage_pool_daily.removed_bytes+excluded.removed_bytes,
 restored_files=storage_pool_daily.restored_files+excluded.restored_files,
 restored_bytes=storage_pool_daily.restored_bytes+excluded.restored_bytes`, repo, at, removed, removedBytes, restored, restoredBytes)
	if err != nil {
		return domain.Internal("record retention usage", err)
	}
	if tag.RowsAffected() != 1 {
		return domain.InvalidState("retention pool missing")
	}
	return nil
}

// Use the live snapshot for today. Missing observations stay absent instead
// of appearing as zero capacity on days when the service was stopped.
func (s *Store) readPoolHistory(ctx context.Context, out *domain.PoolUsageDetail) error {
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT to_char(day,'YYYY-MM-DD'),sampled_at,registered_bytes,logical_bytes,
 removed_files,removed_bytes,restored_files,restored_bytes,collected_blobs,collected_bytes
 FROM storage_pool_daily WHERE pool_id=$1
 AND day BETWEEN (transaction_timestamp() AT TIME ZONE 'UTC')::date - 29 AND (transaction_timestamp() AT TIME ZONE 'UTC')::date
 ORDER BY day`, out.PoolID)
	if err != nil {
		return domain.Internal("read storage trend", err)
	}
	history, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domain.PoolUsageDay])
	if err != nil {
		return domain.Internal("decode storage trend", err)
	}
	day := out.MeasuredAt.UTC().Format(time.DateOnly)
	if len(history) == 0 || history[len(history)-1].Day != day {
		history = append(history, domain.PoolUsageDay{Day: day})
	}
	today := &history[len(history)-1]
	today.SampledAt = &out.MeasuredAt
	today.RegisteredBytes = out.PhysicalBytes
	today.LogicalBytes = out.LogicalBytes
	out.History = history
	return nil
}
