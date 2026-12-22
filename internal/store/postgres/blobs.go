package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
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
 AND NOT EXISTS (SELECT 1 FROM retention_recovery_files WHERE blob_id=blobs.id)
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

// A second legacy row can still acquire an asset, so preserve its physical
// object even if it is currently orphaned. A configured but unidentified pool
// may share the same backend and cannot be ruled out.
func (s *Store) legacyBlobDeletionProtection(ctx context.Context, tx pgx.Tx, blob domain.Blob) (identity string, shared, unknown bool, err error) {
	// Serialize legacy claims for the digest so two collectors cannot each
	// discard their row while assuming the other will clean up the object.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", "legacy-blob-gc:"+blob.SHA256); err != nil {
		return "", false, false, err
	}
	return s.checkLegacyBlobBackends(ctx, tx, blob)
}

func (s *Store) checkLegacyBlobBackends(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, blob domain.Blob) (identity string, shared, unknown bool, err error) {
	rows, err := q.Query(ctx, `
		SELECT id, driver, config, backend_identity FROM storage_pools WHERE id = $1
		UNION ALL
		SELECT p.id, p.driver, p.config, p.backend_identity
		FROM blobs b JOIN storage_pools p ON p.id = b.pool_id
		WHERE b.sha256 = $2 AND b.storage_key IS NULL AND b.pool_id <> $1`, blob.PoolID, blob.SHA256)
	if err != nil {
		return "", false, false, err
	}
	pools, err := pgx.CollectRows(rows, pgx.RowToStructByPos[storagePoolLocation])
	if err != nil {
		return "", false, false, err
	}
	var sourceLocations []string
	peerLocations := make(map[string]struct{})
	for _, pool := range pools {
		if string(pool.Config) == "{}" {
			continue
		}
		if pool.Identity == "" || s.blobStores == nil {
			return "", false, true, nil
		}
		config, err := s.revealJSON(poolConfig, pool.ID.String(), pool.Config)
		if err != nil {
			return "", false, false, err
		}
		if s.blobStores.BackendIdentity(pool.Driver, config) != pool.Identity {
			return "", false, true, nil
		}
		locations := append([]string{pool.Identity}, s.blobStores.BackendAliases(pool.Driver, config)...)
		if pool.ID == blob.PoolID {
			identity = pool.Identity
			sourceLocations = locations
			continue
		}
		for _, location := range locations {
			peerLocations[location] = struct{}{}
		}
	}
	for _, location := range sourceLocations {
		if _, match := peerLocations[location]; match {
			return identity, true, false, nil
		}
	}
	return identity, false, false, nil
}

// The guard runs inside the driver, after client resolution and FS directory
// opening. Pool writes take the exclusive side of the lock. Taking the shared
// side without waiting avoids lock cycles with the pool management path.
func (s *Store) guardLegacyBlobDeletion(ctx context.Context, conn *pgx.Conn, blob domain.Blob, expected string, held, uncertain *bool) error {
	if !*held {
		*uncertain = true
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock_shared(hashtextextended($1, 0))", poolDeleteGuardLock).Scan(held); err != nil {
			return err
		}
		*uncertain = false
		if !*held {
			return domain.InvalidState("storage pool configuration is changing")
		}
	}
	identity, shared, unknown, err := s.checkLegacyBlobBackends(ctx, conn, blob)
	if err != nil {
		return err
	}
	if unknown || shared || expected != identity {
		return domain.InvalidState("legacy blob deletion needs another backend check")
	}
	return nil
}

func queueOrphanForDeletion(ctx context.Context, tx pgx.Tx, blob domain.Blob) (string, error) {
	// Skip concurrent FK writers. A fresh snapshot after locking the blob
	// sees references that committed while the candidate was being selected.
	var id domain.BlobID
	if err := tx.QueryRow(ctx, `SELECT id FROM blobs WHERE id = $1 AND pool_id = $2 AND sha256 = $3
		FOR UPDATE SKIP LOCKED`, blob.ID, blob.PoolID, blob.SHA256).Scan(&id); err != nil {
		return "", err
	}
	var storageKey string
	err := tx.QueryRow(ctx, `
		WITH orphan AS (
			DELETE FROM blobs WHERE id = $1
			AND NOT EXISTS (SELECT 1 FROM assets WHERE blob_id = $1)
 AND NOT EXISTS (SELECT 1 FROM retention_recovery_files WHERE blob_id=$1)
			RETURNING id, pool_id, sha256, size_bytes, created_at, storage_key
		)
		INSERT INTO pending_blob_deletes (id, pool_id, sha256, size_bytes, created_at, storage_key,was_registered)
 SELECT *,TRUE FROM orphan RETURNING COALESCE(storage_key, '')`, id).Scan(&storageKey)
	return storageKey, err
}

func (s *Store) claimBlobDeletion(ctx context.Context, conn *pgx.Conn, blob domain.Blob) (key, identity string, collectedWithoutIO bool, err error) {
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockBlob(ctx, tx, blob); err != nil {
			return err
		}
		var storageKey string
		err := tx.QueryRow(ctx, `SELECT COALESCE(d.storage_key, '') FROM pending_blob_deletes d
			WHERE d.id = $1 AND d.pool_id = $2 AND d.sha256 = $3 AND `+blobDeleteDue+`
			AND `+blobDeleteOwnerInactive+` FOR UPDATE`, blob.ID, blob.PoolID, blob.SHA256).Scan(&storageKey)
		if err == pgx.ErrNoRows {
			storageKey, err = queueOrphanForDeletion(ctx, tx, blob)
			if err == pgx.ErrNoRows {
				return nil
			}
		}
		if err != nil {
			return err
		}

		if storageKey == "" {
			confirmed, shared, unknown, err := s.legacyBlobDeletionProtection(ctx, tx, blob)
			if err != nil {
				return err
			}
			switch {
			case shared:
				_, err := tx.Exec(ctx, "DELETE FROM pending_blob_deletes WHERE id = $1", blob.ID)
				collectedWithoutIO = err == nil
				return err
			case unknown:
				_, err := tx.Exec(ctx, `UPDATE pending_blob_deletes
					SET owner_pid = NULL, owner_started_at = NULL, retry_after = now() + interval '5 minutes'
					WHERE id = $1`, blob.ID)
				return err
			}
			storageKey, identity = blob.SHA256, confirmed
		} else if err := tx.QueryRow(ctx, "SELECT backend_identity FROM storage_pools WHERE id = $1", blob.PoolID).Scan(&identity); err != nil {
			return err
		}

		_, err = tx.Exec(ctx, `UPDATE pending_blob_deletes
			SET owner_pid = pg_backend_pid(),
			    owner_started_at = (SELECT backend_start FROM pg_catalog.pg_stat_activity WHERE pid = pg_backend_pid()),
			    needs_recheck = FALSE, gc_claimed = TRUE
			WHERE id = $1`, blob.ID)
		key = storageKey
		return err
	})
	return key, identity, collectedWithoutIO, err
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
	key, identity, collectedWithoutIO, err := s.claimBlobDeletion(ctx, conn.Conn(), blob)
	if err != nil {
		return false, domain.Internal("claim blob deletion", err)
	}
	if key == "" {
		sessionMayOwn = false
		return collectedWithoutIO, nil
	}

	removeCtx := spi.WithBlobDeletionIdentity(ctx, identity)
	boundLegacy := key == blob.SHA256 && identity != ""
	verified := false
	if boundLegacy {
		var guardHeld, guardUncertain bool
		defer func() {
			if guardUncertain {
				sessionMayOwn = true
			}
			if guardHeld {
				unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
				defer cancel()
				var unlocked bool
				err := conn.QueryRow(unlockCtx, "SELECT pg_advisory_unlock_shared(hashtextextended($1, 0))", poolDeleteGuardLock).Scan(&unlocked)
				if err != nil || !unlocked {
					sessionMayOwn = true
				}
			}
		}()
		removeCtx = spi.WithBlobDeletionGuard(removeCtx, func(ctx context.Context) error {
			err := s.guardLegacyBlobDeletion(ctx, conn.Conn(), blob, identity, &guardHeld, &guardUncertain)
			verified = err == nil
			return err
		})
	}
	removeErr := remove(removeCtx, key)
	if removeErr == nil && boundLegacy && !verified {
		removeErr = domain.InvalidState("legacy blob deletion did not verify its backend")
	}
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
		// Only the owner finalizing a successful storage operation records
		// bytes. Shared legacy aliases are retired earlier without storage I/O.
		var done bool
		err := conn.QueryRow(ctx, `WITH finished AS (
    DELETE FROM pending_blob_deletes WHERE id=$1 AND owner_pid=pg_backend_pid() AND NOT needs_recheck
    RETURNING pool_id,size_bytes,was_registered
  ), accounted AS (
    INSERT INTO storage_pool_daily(pool_id,day,collected_blobs,collected_bytes)
    SELECT pool_id,(statement_timestamp() AT TIME ZONE 'UTC')::date,1,size_bytes FROM finished WHERE was_registered
    ON CONFLICT(pool_id,day) DO UPDATE SET collected_blobs=storage_pool_daily.collected_blobs+1,
       collected_bytes=storage_pool_daily.collected_bytes+excluded.collected_bytes
  ) SELECT EXISTS(SELECT 1 FROM finished)`, id).Scan(&done)
		if err != nil || done {
			return done, err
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
