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

var _ spi.OperationsStore = (*Store)(nil)

const jobTail = " attempts, max_attempts, run_after, locked_by, locked_at, lease_until, last_error, created_by, repo_id, started_at, completed_at, created_at, updated_at, acknowledged_at, acknowledged_by, acknowledgement_reason"

const jobColumns = "id, kind, status, payload, result," + jobTail

// Keep path samples off list pages. Full comparisons are only read by job ID.
const jobListColumns = "id, kind, status, payload, CASE WHEN kind='retention_impact' THEN result - 'items' ELSE result END," + jobTail

func scanJob(row pgx.Row) (j domain.AsyncJob, err error) {
	err = row.Scan(&j.ID, &j.Kind, &j.Status, &j.Payload, &j.Result, &j.Attempts, &j.MaxAttempts, &j.RunAfter,
		&j.LockedBy, &j.LockedAt, &j.LeaseUntil, &j.LastError, &j.CreatedBy, &j.RepoID, &j.StartedAt, &j.CompletedAt,
		&j.CreatedAt, &j.UpdatedAt, &j.AcknowledgedAt, &j.AcknowledgedBy, &j.AcknowledgementReason)
	return j, err
}

func (s *Store) EnqueueAsyncJob(ctx context.Context, job domain.AsyncJob) (domain.AsyncJob, error) {
	return enqueueAsyncJob(ctx, s.readQueries(ctx), job)
}

func enqueueAsyncJob(ctx context.Context, db rowQuerier, job domain.AsyncJob) (domain.AsyncJob, error) {
	if !job.Kind.Valid() {
		return domain.AsyncJob{}, domain.InvalidInput("invalid job kind")
	}
	if job.ID.IsZero() {
		job.ID = domain.NewAsyncJobID()
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 5
	}
	if job.CreatedBy == "" {
		job.CreatedBy = "system"
	}
	var runAfter *time.Time
	if !job.RunAfter.IsZero() {
		runAfter = &job.RunAfter
	}
	out, err := scanJob(db.QueryRow(ctx, `
		INSERT INTO async_jobs (id, kind, status, payload, max_attempts, run_after, created_by, repo_id)
		VALUES ($1, $2, 'queued', $3::jsonb, $4, COALESCE($5, NOW()), $6, $7) RETURNING `+jobColumns,
		job.ID, job.Kind, ensureJSON(job.Payload), job.MaxAttempts, runAfter, job.CreatedBy, job.RepoID))
	if err != nil {
		return out, domain.Internal("enqueue job", err)
	}
	return out, nil
}

func (s *Store) GetAsyncJob(ctx context.Context, id domain.AsyncJobID) (domain.AsyncJob, error) {
	j, err := scanJob(s.pool.QueryRow(ctx, "SELECT "+jobColumns+" FROM async_jobs WHERE id = $1", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return j, domain.NotFound("job not found")
	}
	if err != nil {
		return j, domain.Internal("get job", err)
	}
	return j, nil
}

func (s *Store) ListAsyncJobs(ctx context.Context, filter domain.AsyncJobFilter) ([]domain.AsyncJob, int64, error) {
	const where = ` FROM async_jobs WHERE ($1 = '' OR kind = $1) AND ($2 = '' OR status = $2) AND ($3::uuid IS NULL OR repo_id = $3)
       AND ($4 = '' OR (status IN ('failed', 'dead_letter') AND
           (($4 = 'open' AND acknowledged_at IS NULL) OR ($4 = 'acknowledged' AND acknowledged_at IS NOT NULL))))`
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, domain.Internal("begin job list", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var total int64
	if err := tx.QueryRow(ctx, "SELECT COUNT(*)"+where, filter.Kind, filter.Status, filter.RepoID, filter.Attention).Scan(&total); err != nil {
		return nil, 0, domain.Internal("count jobs", err)
	}
	rows, err := tx.Query(ctx, "SELECT "+jobListColumns+where+" ORDER BY created_at DESC, id DESC LIMIT $5 OFFSET $6",
		filter.Kind, filter.Status, filter.RepoID, filter.Attention, limit, max(0, filter.Offset))
	if err != nil {
		return nil, 0, domain.Internal("list jobs", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.AsyncJob, error) { return scanJob(row) })
	if err != nil {
		return nil, 0, domain.Internal("scan jobs", err)
	}
	return items, total, nil
}

func (s *Store) ClaimNextAsyncJob(ctx context.Context, workerID string, lease time.Duration) (domain.AsyncJob, bool, error) {
	if workerID == "" || lease.Microseconds() <= 0 {
		return domain.AsyncJob{}, false, domain.InvalidInput("worker ID and positive job lease are required")
	}
	j, err := scanJob(s.pool.QueryRow(ctx, `
		UPDATE async_jobs SET status = 'running', result = CASE WHEN kind='retention_impact' THEN '{}'::jsonb ELSE result END, attempts = attempts + 1, locked_by = $1,
			locked_at = NOW(), lease_until = NOW() + $2::bigint * INTERVAL '1 microsecond',
			started_at = COALESCE(started_at, NOW()), updated_at = NOW()
		WHERE id = (
			SELECT id FROM async_jobs
			WHERE (status = 'queued' AND run_after <= NOW())
			   OR (status = 'running' AND lease_until IS NOT NULL AND lease_until < NOW())
			ORDER BY run_after, created_at, id LIMIT 1 FOR UPDATE SKIP LOCKED
		) RETURNING `+jobColumns, workerID, lease.Microseconds()))
	if errors.Is(err, pgx.ErrNoRows) {
		return j, false, nil
	}
	if err != nil {
		return j, false, domain.Internal("claim job", err)
	}
	return j, true, nil
}

func (s *Store) ExtendAsyncJobLease(ctx context.Context, id domain.AsyncJobID, workerID string, lease time.Duration) error {
	_, attempt := spi.JobLeaseFromContext(ctx)
	tag, err := s.pool.Exec(ctx, `
		UPDATE async_jobs SET lease_until = NOW() + $3::bigint * INTERVAL '1 microsecond', updated_at = NOW()
		WHERE id = $1 AND status = 'running' AND locked_by = $2 AND lease_until > NOW()
		  AND ($4 = 0 OR attempts = $4)
	`, id, workerID, lease.Microseconds(), attempt)
	return jobWriteError(tag.RowsAffected(), err)
}

func (s *Store) CompleteAsyncJob(ctx context.Context, id domain.AsyncJobID, result json.RawMessage) error {
	workerID, attempt := spi.JobLeaseFromContext(ctx)
	tag, err := s.pool.Exec(ctx, `
		UPDATE async_jobs SET status = 'succeeded', result = $2::jsonb, last_error = '',
			locked_by = '', locked_at = NULL, lease_until = NULL, completed_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND status = 'running' AND lease_until > NOW()
		  AND ($3 = '' OR (locked_by = $3 AND attempts = $4))
	`, id, ensureJSON(result), workerID, attempt)
	return jobWriteError(tag.RowsAffected(), err)
}

func (s *Store) FailAsyncJob(ctx context.Context, id domain.AsyncJobID, errMsg string, nextRunAt time.Time, deadLetter bool) error {
	workerID, attempt := spi.JobLeaseFromContext(ctx)
	tag, err := s.pool.Exec(ctx, `
		UPDATE async_jobs SET status = CASE WHEN $4 THEN 'dead_letter' ELSE 'queued' END,
			last_error = $2, run_after = $3, locked_by = '', locked_at = NULL, lease_until = NULL,
			completed_at = CASE WHEN $4 THEN NOW() END, updated_at = NOW()
		WHERE id = $1 AND status = 'running' AND lease_until > NOW()
		  AND ($5 = '' OR (locked_by = $5 AND attempts = $6))
	`, id, errMsg, nextRunAt, deadLetter, workerID, attempt)
	return jobWriteError(tag.RowsAffected(), err)
}

func jobWriteError(affected int64, err error) error {
	if err != nil {
		return domain.Internal("update job lease or result", err)
	}
	if affected == 0 {
		return domain.Conflict("job lease is no longer held")
	}
	return nil
}

func (s *Store) RetryAsyncJob(ctx context.Context, id domain.AsyncJobID) (domain.AsyncJob, error) {
	// Only a worker may retry its own scheduled plan. Manual retries must
	// never turn a terminal job into a fresh unattended deletion.
	return s.transitionJob(ctx, id, `
		UPDATE async_jobs SET status = 'queued', attempts = 0, run_after = NOW(), last_error = '',
			result = '{}'::jsonb, started_at = NULL, completed_at = NULL, updated_at = NOW()
		WHERE id = $1 AND status IN ('failed', 'dead_letter', 'canceled')
		  AND (kind <> 'retention_run' OR payload->'dryRun' = 'true'::jsonb) RETURNING `)
}

func (s *Store) CancelAsyncJob(ctx context.Context, id domain.AsyncJobID) (domain.AsyncJob, error) {
	return s.transitionJob(ctx, id, `
		UPDATE async_jobs SET status = 'canceled', locked_by = '', locked_at = NULL, lease_until = NULL,
			completed_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND status IN ('queued', 'running') RETURNING `)
}

func (s *Store) transitionJob(ctx context.Context, id domain.AsyncJobID, query string) (domain.AsyncJob, error) {
	j, err := scanJob(s.pool.QueryRow(ctx, query+jobColumns, id))
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.GetAsyncJob(ctx, id); err != nil {
			return j, err
		}
		return j, domain.InvalidState("job cannot be transitioned from its current status")
	}
	if err != nil {
		return j, domain.Internal("transition job", err)
	}
	return j, nil
}

func (s *Store) TryAcquireLease(ctx context.Context, key, holderID string, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO scheduler_leases (lease_key, holder_id, leased_until)
		VALUES ($1, $2, NOW() + $3::bigint * INTERVAL '1 microsecond')
		ON CONFLICT (lease_key) DO UPDATE SET holder_id = EXCLUDED.holder_id,
			leased_until = EXCLUDED.leased_until, updated_at = NOW()
		WHERE scheduler_leases.leased_until < NOW() OR scheduler_leases.holder_id = $2
	`, key, holderID, ttl.Microseconds())
	if err != nil {
		return false, domain.Internal("acquire scheduler lease", err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Store) TryWithAdvisoryLock(ctx context.Context, key string, fn func(context.Context) error) (locked bool, resultErr error) {
	if cap(s.advisorySlots) == 0 {
		return false, domain.StorageError("advisory locks require at least two database connections", nil)
	}
	// Leave a connection available for database work inside the callback.
	select {
	case s.advisorySlots <- struct{}{}:
		defer func() { <-s.advisorySlots }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return false, domain.Internal("reserve advisory lock connection", err)
	}
	defer conn.Release()
	var acquired bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1, 0))", key).Scan(&acquired); err != nil {
		// A canceled query may have acquired the lock before its response was lost.
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = conn.Hijack().Close(closeCtx)
		return false, domain.Internal("acquire advisory lock", err)
	}
	if !acquired {
		return false, nil
	}
	lockCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	session := &advisoryPublicationSession{store: s, conn: conn, busy: make(chan struct{}, 1), cancel: stop}
	defer func() {
		session.busy <- struct{}{}
		session.conn = nil
		defer func() { <-session.busy }()

		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		var unlocked bool
		if !conn.Conn().IsClosed() {
			_ = conn.QueryRow(unlockCtx, "SELECT pg_advisory_unlock(hashtextextended($1, 0))", key).Scan(&unlocked)
		}
		if !unlocked {
			stop(errAdvisorySessionLost)
			if !errors.Is(resultErr, errAdvisorySessionLost) {
				resultErr = errors.Join(resultErr, errAdvisorySessionLost)
			}
			closeCtx, stopClose := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer stopClose()
			_ = conn.Hijack().Close(closeCtx)
		}
	}()
	err = fn(context.WithValue(lockCtx, advisoryPublicationKey{}, session))
	if cause := context.Cause(lockCtx); cause != nil {
		return true, errors.Join(err, cause)
	}
	return true, err
}

func (s *Store) RecordImpactProgress(ctx context.Context, id domain.AsyncJobID, completed int) error {
	owner, attempt := spi.JobLeaseFromContext(ctx)
	if owner == "" || attempt < 1 {
		return domain.Conflict("impact analysis requires a worker lease")
	}
	tag, err := s.pool.Exec(ctx, `UPDATE async_jobs SET result=jsonb_build_object('completed',$4::int),updated_at=clock_timestamp()
 WHERE id=$1 AND kind='retention_impact' AND status='running' AND locked_by=$2 AND attempts=$3 AND lease_until>clock_timestamp()`, id, owner, attempt, completed)
	return jobWriteError(tag.RowsAffected(), err)
}
