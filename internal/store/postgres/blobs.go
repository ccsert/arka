package postgres

import (
	"context"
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
			WHERE pool_id = $1 AND sha256 = $2`, blob.PoolID, blob.SHA256)
		if err != nil || tag.RowsAffected() != 0 {
			pending = tag.RowsAffected() != 0
			return err
		}
		return tx.QueryRow(ctx, `
			INSERT INTO blobs (id, pool_id, sha256, sha1, md5, size_bytes, sha512)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (pool_id, sha256) DO UPDATE SET sha512 = COALESCE(NULLIF(blobs.sha512, ''), EXCLUDED.sha512)
			RETURNING id, pool_id, sha256, sha1, md5, size_bytes, created_at, sha512
		`, blob.ID, blob.PoolID, blob.SHA256, blob.SHA1, blob.MD5, blob.SizeBytes, blob.SHA512).Scan(
			&out.ID, &out.PoolID, &out.SHA256, &out.SHA1, &out.MD5, &out.SizeBytes, &out.CreatedAt, &out.SHA512)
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
		SELECT id, pool_id, sha256, size_bytes, created_at FROM (
			SELECT id, pool_id, sha256, size_bytes, created_at FROM blobs
			WHERE NOT EXISTS (SELECT 1 FROM assets WHERE blob_id = blobs.id)
			UNION ALL
			SELECT id, pool_id, sha256, size_bytes, created_at FROM pending_blob_deletes d
			WHERE `+blobDeleteOwnerInactive+`
		) candidates ORDER BY created_at, id
		LIMIT $1
	`, min(limit, 2000))
	if err != nil {
		return nil, domain.Internal("list unreferenced blobs", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (b domain.Blob, err error) {
		err = row.Scan(&b.ID, &b.PoolID, &b.SHA256, &b.SizeBytes, &b.CreatedAt)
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
const blobDeleteOwnerInactive = `(d.owner_pid IS NULL OR NOT EXISTS (
	SELECT 1 FROM pg_catalog.pg_stat_activity AS a
	WHERE a.pid = d.owner_pid
	  AND (d.owner_started_at IS NULL OR a.backend_start IS NULL OR a.backend_start = d.owner_started_at)
))`

func claimBlobDeletion(ctx context.Context, conn *pgx.Conn, blob domain.Blob) (claimed bool, err error) {
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, blob); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
			UPDATE pending_blob_deletes d
			SET owner_pid = pg_backend_pid(), owner_started_at = a.backend_start, needs_recheck = FALSE
			FROM pg_catalog.pg_stat_activity a
			WHERE d.id = $1 AND d.pool_id = $2 AND d.sha256 = $3
			  AND a.pid = pg_backend_pid() AND `+blobDeleteOwnerInactive, blob.ID, blob.PoolID, blob.SHA256)
		if err != nil || tag.RowsAffected() != 0 {
			claimed = tag.RowsAffected() != 0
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
		tag, err = tx.Exec(ctx, `
			WITH orphan AS (
				DELETE FROM blobs WHERE id = $1
				AND NOT EXISTS (SELECT 1 FROM assets WHERE blob_id = $1)
				RETURNING id, pool_id, sha256, size_bytes, created_at
			)
			INSERT INTO pending_blob_deletes (id, pool_id, sha256, size_bytes, created_at, owner_pid, owner_started_at)
			SELECT o.*, pg_backend_pid(), (SELECT backend_start
				FROM pg_catalog.pg_stat_activity WHERE pid = pg_backend_pid())
			FROM orphan o
		`, id)
		claimed = tag.RowsAffected() != 0
		return err
	})
	return claimed, err
}

func (s *Store) CollectBlob(ctx context.Context, blob domain.Blob, remove func(context.Context) error) (bool, error) {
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
	claimed, err := claimBlobDeletion(ctx, conn.Conn(), blob)
	if err != nil {
		return false, domain.Internal("claim blob deletion", err)
	}
	if !claimed {
		sessionMayOwn = false
		return false, nil
	}

	removeErr := remove(ctx)
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	deleted, err := finishBlobDeletion(finishCtx, conn.Conn(), blob.ID, removeErr == nil)
	if err != nil {
		return false, domain.Internal("finalize blob deletion", err)
	}
	sessionMayOwn = false
	return deleted, removeErr
}

func finishBlobDeletion(ctx context.Context, conn *pgx.Conn, id domain.BlobID, removed bool) (bool, error) {
	if removed {
		tag, err := conn.Exec(ctx, `DELETE FROM pending_blob_deletes
			WHERE id = $1 AND owner_pid = pg_backend_pid() AND NOT needs_recheck`, id)
		if err != nil || tag.RowsAffected() != 0 {
			return tag.RowsAffected() != 0, err
		}
	}
	_, err := conn.Exec(ctx, `UPDATE pending_blob_deletes
		SET owner_pid = NULL, owner_started_at = NULL
		WHERE id = $1 AND owner_pid = pg_backend_pid()`, id)
	return false, err
}
