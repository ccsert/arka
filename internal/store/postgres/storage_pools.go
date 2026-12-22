package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const poolColumns = "id, name, driver, config, is_default, created_at, updated_at"
const poolWriteLock = "storage_pools:write"
const poolDeleteGuardLock = "storage_pools:legacy-delete"

var errPoolDeleteGuardBusy = errors.New("storage pool GC coordination lock is busy")

type storagePoolLocation struct {
	ID       domain.PoolID
	Driver   string
	Config   json.RawMessage
	Identity string
}

func (s *Store) resolvePoolIdentity(pool storagePoolLocation) (string, error) {
	config, err := s.revealJSON(poolConfig, pool.ID.String(), pool.Config)
	if err != nil {
		return "", err
	}
	return s.blobStores.BackendIdentity(pool.Driver, config), nil
}

// RefreshPoolBackendIdentities serializes with pool writes. Recheck existing
// fingerprints as well, since a configured directory can be moved or retargeted.
func (s *Store) RefreshPoolBackendIdentities(ctx context.Context) error {
	if s.blobStores == nil {
		return nil
	}
	return s.startupPoolTransaction(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, driver, config, backend_identity FROM storage_pools
			WHERE backend_identity <> '' OR config <> '{}'::jsonb FOR UPDATE`)
		if err != nil {
			return err
		}
		pools, err := pgx.CollectRows(rows, pgx.RowToStructByPos[storagePoolLocation])
		if err != nil {
			return err
		}
		for _, pool := range pools {
			identity, err := s.resolvePoolIdentity(pool)
			if err != nil {
				return err
			}
			if identity != pool.Identity {
				if _, err := tx.Exec(ctx, "UPDATE storage_pools SET backend_identity = $2 WHERE id = $1", pool.ID, identity); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) scanPool(row pgx.Row) (domain.StoragePool, error) {
	var p domain.StoragePool
	err := row.Scan(&p.ID, &p.Name, &p.Driver, &p.Config, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return p, domain.NotFound("storage pool not found")
	case isUniqueViolation(err):
		return p, domain.Conflict("storage pool with this name already exists")
	case err != nil:
		return p, domain.Internal("write storage pool", err)
	default:
		p.Config, err = s.revealJSON(poolConfig, p.ID.String(), p.Config)
		return p, err
	}
}

// Pool mutations share a transaction lock so two default changes cannot race,
// including bootstrap on an empty database.
func (s *Store) poolTransaction(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Internal("begin storage pool transaction", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", poolWriteLock); err != nil {
		return domain.Internal("lock storage pools", err)
	}
	var locked bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))", poolDeleteGuardLock).Scan(&locked); err != nil {
		return domain.Internal("coordinate storage pool change with blob deletion", err)
	}
	if !locked {
		conflict := domain.Conflict("legacy blob deletion is in progress, retry the storage pool change")
		conflict.Cause = errPoolDeleteGuardBusy
		return conflict
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Internal("commit storage pool transaction", err)
	}
	return nil
}

// Startup can briefly overlap a collector from another replica. Retry only
// the explicit GC lock conflict after releasing the failed transaction.
func (s *Store) startupPoolTransaction(ctx context.Context, fn func(pgx.Tx) error) error {
	deadline := time.Now().Add(5 * time.Second)
	for delay := 25 * time.Millisecond; ; delay = min(2*delay, 250*time.Millisecond) {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := s.poolTransaction(ctx, fn)
		if !errors.Is(err, errPoolDeleteGuardBusy) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return err
		}
		timer := time.NewTimer(min(delay, remaining))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *Store) EnsureDefaultPool(ctx context.Context, pool domain.StoragePool) (out domain.StoragePool, err error) {
	err = s.startupPoolTransaction(ctx, func(tx pgx.Tx) error {
		out, err = s.scanPool(tx.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE is_default LIMIT 1"))
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		pool.IsDefault = true
		out, err = s.insertPool(ctx, tx, pool)
		return err
	})
	return out, err
}

func (s *Store) insertPool(ctx context.Context, tx pgx.Tx, pool domain.StoragePool) (domain.StoragePool, error) {
	if pool.ID.IsZero() {
		pool.ID = domain.NewPoolID()
	}
	config := ensureJSON(pool.Config)
	return s.scanPool(tx.QueryRow(ctx, `
		INSERT INTO storage_pools (id, name, driver, config, is_default, backend_identity)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6) RETURNING `+poolColumns,
		pool.ID, pool.Name, pool.Driver, s.seal(poolConfig, pool.ID.String(), string(config)), pool.IsDefault,
		s.blobStores.BackendIdentity(pool.Driver, config)))
}

func clearOtherDefaults(ctx context.Context, tx pgx.Tx, id domain.PoolID) error {
	if _, err := tx.Exec(ctx, "UPDATE storage_pools SET is_default = FALSE, updated_at = NOW() WHERE is_default AND id <> $1", id); err != nil {
		return domain.Internal("clear previous default storage pool", err)
	}
	return nil
}

func (s *Store) CreatePool(ctx context.Context, pool domain.StoragePool) (out domain.StoragePool, err error) {
	err = s.poolTransaction(ctx, func(tx pgx.Tx) error {
		if pool.IsDefault {
			if err := clearOtherDefaults(ctx, tx, pool.ID); err != nil {
				return err
			}
		}
		out, err = s.insertPool(ctx, tx, pool)
		return err
	})
	return out, err
}

func (s *Store) UpdatePool(ctx context.Context, pool domain.StoragePool) (out domain.StoragePool, err error) {
	err = s.poolTransaction(ctx, func(tx pgx.Tx) error {
		current, err := s.scanPool(tx.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE id = $1 FOR UPDATE", pool.ID))
		if err != nil {
			return err
		}
		if !pool.UpdatedAt.IsZero() && !current.UpdatedAt.Equal(pool.UpdatedAt) {
			return domain.Conflict("storage pool changed during update")
		}
		identity := s.blobStores.BackendIdentity(current.Driver, ensureJSON(pool.Config))
		if !bytes.Equal(current.Config, pool.Config) && (identity == "" || identity != s.blobStores.BackendIdentity(current.Driver, current.Config)) {
			var protected bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM retention_recovery_files f JOIN blobs b ON b.id=f.blob_id WHERE b.pool_id=$1)`, pool.ID).Scan(&protected); err != nil {
				return domain.Internal("check protected storage", err)
			}
			if protected {
				return domain.Conflict("storage pool has protected retention files")
			}
		}
		if current.IsDefault && !pool.IsDefault {
			return domain.InvalidState("select another default storage pool first")
		}
		if pool.IsDefault {
			if err := clearOtherDefaults(ctx, tx, pool.ID); err != nil {
				return err
			}
		}
		config := ensureJSON(pool.Config)
		out, err = s.scanPool(tx.QueryRow(ctx, `
			UPDATE storage_pools SET name = $2, config = $3::jsonb, is_default = $4, backend_identity = $5, updated_at = NOW()
			WHERE id = $1 RETURNING `+poolColumns, pool.ID, pool.Name,
			s.seal(poolConfig, pool.ID.String(), string(config)), pool.IsDefault, s.blobStores.BackendIdentity(current.Driver, config)))
		return err
	})
	return out, err
}

func (s *Store) DeletePool(ctx context.Context, id domain.PoolID) error {
	return s.poolTransaction(ctx, func(tx pgx.Tx) error {
		pool, err := s.scanPool(tx.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE id = $1", id))
		if err != nil {
			return err
		}
		if pool.IsDefault {
			return domain.InvalidState("cannot delete the default storage pool")
		}
		_, err = tx.Exec(ctx, "DELETE FROM storage_pools WHERE id = $1", id)
		if isForeignKeyViolation(err) {
			return domain.Conflict("storage pool is still referenced by repositories or blobs")
		}
		if err != nil {
			return domain.Internal("delete storage pool", err)
		}
		return nil
	})
}

func (s *Store) GetDefaultPool(ctx context.Context) (domain.StoragePool, error) {
	return s.scanPool(s.pool.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE is_default LIMIT 1"))
}

func (s *Store) StoragePoolUsageStats(ctx context.Context, id domain.PoolID) (domain.StoragePoolUsage, error) {
	usage := domain.StoragePoolUsage{PoolID: id}
	err := s.pool.QueryRow(ctx, `
		SELECT (SELECT COUNT(*) FROM repositories WHERE pool_id = $1), COUNT(*), COALESCE(SUM(size_bytes), 0)
		FROM blobs WHERE pool_id = $1
	`, id).Scan(&usage.RepositoryCount, &usage.BlobCount, &usage.TotalBytes)
	if err != nil {
		return usage, domain.Internal("read storage pool usage", err)
	}
	return usage, nil
}

func (s *Store) ListPoolUsage(ctx context.Context) (map[domain.PoolID]domain.StoragePoolUsage, error) {
	rows, err := s.pool.Query(ctx, `WITH r AS (SELECT pool_id,count(*) n FROM repositories GROUP BY pool_id),
		b AS (SELECT pool_id,count(*) n,sum(size_bytes) bytes FROM blobs GROUP BY pool_id)
		SELECT p.id,coalesce(r.n,0),coalesce(b.n,0),coalesce(b.bytes,0) FROM storage_pools p
		LEFT JOIN r ON r.pool_id=p.id LEFT JOIN b ON b.pool_id=p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stats := make(map[domain.PoolID]domain.StoragePoolUsage)
	for rows.Next() {
		var u domain.StoragePoolUsage
		if err := rows.Scan(&u.PoolID, &u.RepositoryCount, &u.BlobCount, &u.TotalBytes); err != nil {
			return nil, err
		}
		stats[u.PoolID] = u
	}
	return stats, rows.Err()
}

func (s *Store) PoolUsageDetail(ctx context.Context, id domain.PoolID) (domain.PoolUsageDetail, error) {
	var out domain.PoolUsageDetail
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		q := s.readQueries(ctx)
		err := q.QueryRow(ctx, `SELECT id,transaction_timestamp() FROM storage_pools WHERE id=$1`, id).Scan(&out.PoolID, &out.MeasuredAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("storage pool not found")
		}
		if err != nil {
			return err
		}
		// Active references take precedence over holds. An expired hold is
		// still protected until live GC releases the reference.
		err = q.QueryRow(ctx, `WITH inventory AS MATERIALIZED (
  SELECT b.size_bytes,CASE
   WHEN EXISTS(SELECT FROM assets a WHERE a.blob_id=b.id) THEN 'active'
   WHEN EXISTS(SELECT FROM retention_recovery_files h WHERE h.blob_id=b.id) THEN 'held'
   ELSE 'orphan' END AS state
  FROM blobs b WHERE b.pool_id=$1
  )
  SELECT count(*),coalesce(sum(size_bytes),0),
   count(*) FILTER(WHERE state='active'),coalesce(sum(size_bytes) FILTER(WHERE state='active'),0),
   count(*) FILTER(WHERE state='held'),coalesce(sum(size_bytes) FILTER(WHERE state='held'),0),
   count(*) FILTER(WHERE state='orphan'),coalesce(sum(size_bytes) FILTER(WHERE state='orphan'),0)
  FROM inventory`, id).Scan(&out.BlobCount, &out.PhysicalBytes, &out.ActiveBlobs, &out.ActiveBytes,
			&out.HeldBlobs, &out.HeldBytes, &out.ReclaimableBlobCount, &out.ReclaimableBytes)
		if err != nil {
			return domain.Internal("read registered pool usage", err)
		}
		err = q.QueryRow(ctx, `SELECT count(*),coalesce(sum(size_bytes),0),count(*) FILTER(WHERE attempt_count>0)
   FROM pending_blob_deletes WHERE pool_id=$1 AND was_registered`, id).Scan(&out.PendingBlobs, &out.PendingBytes, &out.RetryBlobs)
		if err != nil {
			return err
		}
		rows, err := q.Query(ctx, "SELECT id,name,asset_count,used_bytes,quota_bytes,quota_warn_percent FROM repositories WHERE pool_id=$1 ORDER BY name,id", id)
		if err != nil {
			return err
		}
		out.Repositories, err = pgx.CollectRows(rows, pgx.RowToStructByPos[domain.PoolRepositoryUsage])
		if err != nil {
			return domain.Internal("read repository usage", err)
		}
		for _, r := range out.Repositories {
			out.LogicalBytes += r.UsedBytes
		}
		return s.readPoolHistory(ctx, &out)
	})
	return out, err
}
