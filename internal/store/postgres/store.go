package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store implements spi.Store backed by a single shared pgxpool.Pool.
type Store struct {
	pool *pgxpool.Pool
}

var _ spi.Store = (*Store)(nil)

func Open(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Pool() *pgxpool.Pool { return s.pool }

func (s *Store) Migrate(ctx context.Context) error {
	return Migrate(ctx, s.pool)
}

func (s *Store) Health(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) Close() {
	s.pool.Close()
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func ensureJSON(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte("{}")
	}
	return raw
}

func (s *Store) EnsureDefaultPool(ctx context.Context, pool domain.StoragePool) (domain.StoragePool, error) {
	if pool.ID.IsZero() {
		pool.ID = domain.NewPoolID()
	}
	var out domain.StoragePool
	err := s.pool.QueryRow(ctx, `
		INSERT INTO storage_pools (id, name, driver, config, is_default)
		VALUES ($1, $2, $3, $4::jsonb, TRUE)
		ON CONFLICT (name) DO UPDATE SET
			driver = EXCLUDED.driver,
			config = EXCLUDED.config,
			is_default = TRUE,
			updated_at = NOW()
		RETURNING id, name, driver, config, is_default, created_at, updated_at
	`, pool.ID, pool.Name, pool.Driver, ensureJSON(pool.Config)).Scan(
		&out.ID, &out.Name, &out.Driver, &out.Config, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.StoragePool{}, domain.Internal("ensure default storage pool", err)
	}
	return out, nil
}

func (s *Store) GetPool(ctx context.Context, id domain.PoolID) (domain.StoragePool, error) {
	var out domain.StoragePool
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, driver, config, is_default, created_at, updated_at
		FROM storage_pools WHERE id = $1
	`, id).Scan(&out.ID, &out.Name, &out.Driver, &out.Config, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoragePool{}, domain.NotFound("storage pool not found")
	}
	if err != nil {
		return domain.StoragePool{}, domain.Internal("get storage pool", err)
	}
	return out, nil
}

func (s *Store) GetPoolByName(ctx context.Context, name string) (domain.StoragePool, error) {
	var out domain.StoragePool
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, driver, config, is_default, created_at, updated_at
		FROM storage_pools WHERE name = $1
	`, name).Scan(&out.ID, &out.Name, &out.Driver, &out.Config, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.StoragePool{}, domain.NotFound("storage pool not found")
	}
	if err != nil {
		return domain.StoragePool{}, domain.Internal("get storage pool by name", err)
	}
	return out, nil
}

func (s *Store) ListPools(ctx context.Context) ([]domain.StoragePool, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, driver, config, is_default, created_at, updated_at
		FROM storage_pools ORDER BY is_default DESC, name ASC
	`)
	if err != nil {
		return nil, domain.Internal("list storage pools", err)
	}
	defer rows.Close()

	var out []domain.StoragePool
	for rows.Next() {
		var p domain.StoragePool
		if err := rows.Scan(&p.ID, &p.Name, &p.Driver, &p.Config, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, domain.Internal("scan storage pool", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
