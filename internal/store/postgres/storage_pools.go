package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/storage/azure"
	"github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/storage/s3"
	"github.com/jackc/pgx/v5"
)

const poolColumns = "id, name, driver, config, is_default, created_at, updated_at"

func storagePoolBackendIdentity(driver string, config json.RawMessage) string {
	switch driver {
	case "fs":
		return fs.BackendIdentity(config)
	case "s3":
		return s3.BackendIdentity(config)
	case "azure_blob":
		return azure.BackendIdentity(config)
	default:
		return ""
	}
}

// Use the pool write lock so the fingerprint is derived from the configuration
// committed with it, including when multiple replicas run migrations.
func (s *Store) backfillPoolBackendIdentities(ctx context.Context) error {
	return s.poolTransaction(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, driver, config FROM storage_pools
			WHERE backend_identity = '' AND config <> '{}'::jsonb FOR UPDATE`)
		if err != nil {
			return err
		}
		type poolLocation struct {
			ID     domain.PoolID
			Driver string
			Config json.RawMessage
		}
		pools, err := pgx.CollectRows(rows, pgx.RowToStructByPos[poolLocation])
		if err != nil {
			return err
		}
		for _, pool := range pools {
			config, err := s.revealJSON(poolConfig, pool.ID.String(), pool.Config)
			if err != nil {
				return err
			}
			if identity := storagePoolBackendIdentity(pool.Driver, config); identity != "" {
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
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('storage_pools:write', 0))"); err != nil {
		return domain.Internal("lock storage pools", err)
	}
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Internal("commit storage pool transaction", err)
	}
	return nil
}

func (s *Store) EnsureDefaultPool(ctx context.Context, pool domain.StoragePool) (out domain.StoragePool, err error) {
	err = s.poolTransaction(ctx, func(tx pgx.Tx) error {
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
		storagePoolBackendIdentity(pool.Driver, config)))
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
		current, err := s.scanPool(tx.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE id = $1", pool.ID))
		if err != nil {
			return err
		}
		if !pool.UpdatedAt.IsZero() && !current.UpdatedAt.Equal(pool.UpdatedAt) {
			return domain.Conflict("storage pool changed during update")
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
			s.seal(poolConfig, pool.ID.String(), string(config)), pool.IsDefault, storagePoolBackendIdentity(current.Driver, config)))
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
		// Count each registered blob once. GC uses the same absence-of-asset
		// predicate even when many repositories reference the same digest.
		err = q.QueryRow(ctx, `SELECT count(*),coalesce(sum(size_bytes),0),
		count(*) FILTER(WHERE orphan),coalesce(sum(size_bytes) FILTER(WHERE orphan),0)
		FROM (SELECT b.size_bytes,NOT EXISTS(SELECT FROM assets a WHERE a.blob_id=b.id) AS orphan
		FROM blobs b WHERE b.pool_id=$1) inventory`, id).Scan(&out.BlobCount, &out.PhysicalBytes, &out.ReclaimableBlobCount, &out.ReclaimableBytes)
		if err != nil {
			return err
		}
		rows, err := q.Query(ctx, "SELECT id,name,asset_count,used_bytes,quota_bytes FROM repositories WHERE pool_id=$1 ORDER BY name,id", id)
		if err != nil {
			return err
		}
		out.Repositories, err = pgx.CollectRows(rows, pgx.RowToStructByPos[domain.PoolRepositoryUsage])
		return err
	})
	return out, err
}
