package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func lockBlob(ctx context.Context, tx pgx.Tx, blob domain.Blob) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
		"blob:"+blob.PoolID.String()+":"+blob.SHA256)
	return err
}

func (s *Store) UpsertBlob(ctx context.Context, blob domain.Blob) (domain.Blob, error) {
	if blob.ID.IsZero() {
		blob.ID = domain.NewBlobID()
	}
	var out domain.Blob
	var pending bool
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, blob); err != nil {
			return err
		}
		// Put may have created a new object after the collector's Delete.
		// Keep the pending record for another pass if the two operations overlap.
		tag, err := tx.Exec(ctx, `UPDATE pending_blob_deletes SET needs_recheck = TRUE
			WHERE pool_id = $1 AND sha256 = $2 AND storage_key IS NULL`, blob.PoolID, blob.SHA256)
		if err != nil || tag.RowsAffected() != 0 {
			pending = tag.RowsAffected() != 0
			return err
		}
		out, err = insertBlob(ctx, tx, blob)
		return err
	})
	if err != nil {
		return domain.Blob{}, domain.Internal("upsert blob", err)
	}
	if pending {
		return domain.Blob{}, domain.Conflict("blob deletion is pending, retry the upload")
	}
	return out, nil
}

func (s *Store) ListUnreferencedBlobs(ctx context.Context, limit int) ([]domain.Blob, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `
      WITH live AS (
        SELECT id, pool_id, sha256, size_bytes, created_at, storage_key, created_at AS due FROM blobs
        WHERE NOT EXISTS (SELECT 1 FROM assets WHERE blob_id = blobs.id)
        ORDER BY created_at, id LIMIT $1
      ), pending AS (
        SELECT id, pool_id, sha256, size_bytes, created_at, storage_key, retry_after AS due FROM pending_blob_deletes d
        WHERE `+blobDeleteDue+` AND `+blobDeleteOwnerInactive+`
        ORDER BY retry_after, created_at, id LIMIT $1
      )
      SELECT id, pool_id, sha256, size_bytes, created_at, COALESCE(storage_key,'') FROM (
        SELECT * FROM live UNION ALL SELECT * FROM pending
      ) candidates ORDER BY due, created_at, id LIMIT $1`, min(limit, 2000))
	if err != nil {
		return nil, domain.Internal("list unreferenced blobs", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (b domain.Blob, err error) {
		err = row.Scan(&b.ID, &b.PoolID, &b.SHA256, &b.SizeBytes, &b.CreatedAt, &b.StorageKey)
		return b, err
	})
	if err != nil {
		return nil, domain.Internal("read unreferenced blobs", err)
	}
	return items, nil
}

// A reserved session owns the pending record during storage I/O without holding
// a database lock or transaction. A later collector can reclaim a dead session's
// record. The backend start time disambiguates reused PostgreSQL process IDs.
const blobDeleteDue = `d.retry_after <= now() AND (d.lease_expires_at IS NULL OR d.lease_expires_at <= now())`

const blobDeleteOwnerInactive = `(d.owner_pid IS NULL OR NOT EXISTS (
	SELECT 1 FROM pg_catalog.pg_stat_activity AS a
	WHERE a.pid = d.owner_pid
	  AND (d.owner_started_at IS NULL OR a.backend_start IS NULL OR a.backend_start = d.owner_started_at)
))`

func claimBlobDeletion(ctx context.Context, conn *pgx.Conn, blob domain.Blob) (key string, collectedWithoutIO bool, err error) {
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, blob); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `
            UPDATE pending_blob_deletes d
            SET owner_pid = pg_backend_pid(), owner_started_at = a.backend_start,
                needs_recheck = FALSE, gc_claimed = TRUE
            FROM pg_catalog.pg_stat_activity a
            WHERE d.id = $1 AND d.pool_id = $2 AND d.sha256 = $3 AND `+blobDeleteDue+`
              AND a.pid = pg_backend_pid() AND `+blobDeleteOwnerInactive+`
            RETURNING COALESCE(d.storage_key, d.sha256)`,
			blob.ID, blob.PoolID, blob.SHA256).Scan(&key)
		if err != pgx.ErrNoRows {
			return err
		}

		// Skip concurrent FK writers. A fresh snapshot after locking the blob
		// sees references that committed while the candidate was being selected.
		var id domain.BlobID
		err = tx.QueryRow(ctx, `SELECT id FROM blobs WHERE id = $1 AND pool_id = $2 AND sha256 = $3
			FOR UPDATE SKIP LOCKED`, blob.ID, blob.PoolID, blob.SHA256).Scan(&id)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		var removedOrphan bool
		err = tx.QueryRow(ctx, `
			WITH orphan AS (
				DELETE FROM blobs WHERE id = $1
				AND NOT EXISTS (SELECT 1 FROM assets WHERE blob_id = $1)
				RETURNING id, pool_id, sha256, size_bytes, created_at, storage_key
			), pending AS (
				INSERT INTO pending_blob_deletes (id, pool_id, sha256, size_bytes, created_at, storage_key, owner_pid, owner_started_at, gc_claimed)
				SELECT o.*, pg_backend_pid(), (SELECT backend_start
					FROM pg_catalog.pg_stat_activity WHERE pid = pg_backend_pid()), TRUE
				FROM orphan o
				WHERE o.storage_key IS NOT NULL
				   OR NOT EXISTS (
					   SELECT 1
					   FROM blobs b2
					   JOIN storage_pools p1 ON p1.id = o.pool_id
					   JOIN storage_pools p2 ON p2.id = b2.pool_id
					   WHERE b2.pool_id <> o.pool_id
					     AND b2.storage_key IS NULL
					     AND b2.sha256 = o.sha256
					     AND p1.driver = p2.driver
					     AND (
					       (NULLIF(p1.config->>'rootDir', '') IS NOT NULL AND p1.config->>'rootDir' = p2.config->>'rootDir')
					       OR (NULLIF(p1.config->>'bucket', '') IS NOT NULL AND p1.config->>'bucket' = p2.config->>'bucket'
					           AND COALESCE(p1.config->>'endpoint', '') = COALESCE(p2.config->>'endpoint', ''))
					       OR (NULLIF(p1.config->>'container', '') IS NOT NULL AND p1.config->>'container' = p2.config->>'container'
					           AND COALESCE(p1.config->>'accountName', '') = COALESCE(p2.config->>'accountName', '')
					           AND COALESCE(p1.config->>'prefix', '') = COALESCE(p2.config->>'prefix', ''))
					     )
				   )
				RETURNING COALESCE(storage_key, sha256) AS key
			)
			SELECT COALESCE((SELECT key FROM pending), ''), EXISTS (SELECT 1 FROM orphan)
		`, id).Scan(&key, &removedOrphan)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err == nil && removedOrphan && key == "" {
			collectedWithoutIO = true
		}
		return err
	})
	return key, collectedWithoutIO, err
}

func (s *Store) CollectBlob(ctx context.Context, blob domain.Blob, remove func(context.Context, string) error) (bool, error) {
	// Keep connections available for publication while storage I/O is in flight.
	if cap(s.advisorySlots) == 0 {
		return false, domain.StorageError("blob collection requires at least two database connections", nil)
	}
	select {
	case s.advisorySlots <- struct{}{}:
		defer func() { <-s.advisorySlots }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return false, domain.Internal("reserve blob deletion session", err)
	}
	defer conn.Release()
	// Close the session if a claim or finalization has an uncertain outcome.
	sessionMayOwn := true
	defer func() {
		if sessionMayOwn {
			closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = conn.Hijack().Close(closeCtx)
		}
	}()
	key, collectedWithoutIO, err := claimBlobDeletion(ctx, conn.Conn(), blob)
	if err != nil {
		return false, domain.Internal("claim blob deletion", err)
	}
	if key == "" {
		sessionMayOwn = false
		return collectedWithoutIO, nil
	}

	removeErr := remove(ctx, key)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	deleted, err := finishBlobDeletion(finishCtx, conn.Conn(), blob.ID, removeErr)
	if err != nil {
		return false, domain.Internal("finalize blob deletion", err)
	}
	sessionMayOwn = false
	return deleted, removeErr
}

func finishBlobDeletion(ctx context.Context, conn *pgx.Conn, id domain.BlobID, removeErr error) (bool, error) {
	if removeErr == nil {
		tag, err := conn.Exec(ctx, `DELETE FROM pending_blob_deletes
			WHERE id = $1 AND owner_pid = pg_backend_pid() AND NOT needs_recheck`, id)
		if err != nil || tag.RowsAffected() != 0 {
			return tag.RowsAffected() != 0, err
		}
	}
	failure := ""
	if removeErr != nil {
		failure = "physical blob deletion failed"
		if e, ok := domain.AsError(removeErr); ok {
			failure = e.Message
		}
	}
	_, err := conn.Exec(ctx, `UPDATE pending_blob_deletes
        SET owner_pid = NULL, owner_started_at = NULL,
            attempt_count = CASE WHEN $2 <> '' THEN LEAST(attempt_count + 1, 8) ELSE 0 END,
            last_error = $2,
            retry_after = CASE WHEN $2 <> ''
                THEN now() + (5 * (1 << LEAST(attempt_count, 8))) * interval '1 second' ELSE now() END
        WHERE id = $1 AND owner_pid = pg_backend_pid()`, id, failure)
	return false, err
}

// EnqueueDueBlobGC wakes the usual GC worker for ready pending records between
// full scheduled scans. The scheduler lease limits this check to one replica.
func (s *Store) EnqueueDueBlobGC(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var due bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pending_blob_deletes d WHERE `+blobDeleteDue+` AND `+blobDeleteOwnerInactive+`)
    AND NOT EXISTS(SELECT 1 FROM async_jobs WHERE kind='blob_gc' AND status IN ('queued','running'))`).Scan(&due)
		if err != nil || !due {
			return err
		}
		_, err = enqueueAsyncJob(ctx, tx, domain.AsyncJob{Kind: domain.JobKindBlobGC, Payload: json.RawMessage(`{"pendingBlobsOnly":true}`)})
		return err
	})
}
