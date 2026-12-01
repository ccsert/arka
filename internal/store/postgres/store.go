package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ccsert/arka/internal/config"
	credentialcrypto "github.com/ccsert/arka/internal/security/crypto"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store implements spi.Store backed by a single shared pgxpool.Pool.
type Store struct {
	notifications   notificationHub
	keys            *credentialcrypto.Keyring
	pool            *pgxpool.Pool
	blobStores      *spi.BlobStoreRegistry
	downloads       writeGroups[domain.AssetID, *downloadWrite]
	migrationWrites publicationAwareMigrationWrites
	advisorySlots   chan struct{}
}

var _ spi.Store = (*Store)(nil)

func Open(ctx context.Context, databaseURL string) (*Store, error) {
	return OpenWithBlobStoreRegistry(ctx, databaseURL, nil)
}

func OpenWithBlobStoreRegistry(ctx context.Context, databaseURL string, blobStores *spi.BlobStoreRegistry) (*Store, error) {
	keys, err := config.CredentialKeys()
	if err != nil {
		return nil, err
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	buildDefaultWatcher := cfg.ConnConfig.BuildContextWatcherHandler
	cfg.ConnConfig.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &publicationCancelWatcher{
			defaultHandler: buildDefaultWatcher(conn),
			// pgx sends a PostgreSQL CancelRequest on a separate transport and
			// drains it before reusing the session. The socket deadline is only
			// the fallback when the server or network stops responding.
			protocolHandler: &pgconn.CancelRequestContextWatcherHandler{Conn: conn, DeadlineDelay: publicationCleanupTimeout},
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	// Keep a quarter of query connections (at least one) available for normal
	// requests and heartbeats while callbacks hold session-level advisory locks.
	return &Store{keys: keys, pool: pool, blobStores: blobStores,
		advisorySlots: make(chan struct{}, max(0, int(cfg.MaxConns)-max(1, int(cfg.MaxConns)/4)))}, nil
}

func (s *Store) Pool() *pgxpool.Pool { return s.pool }

func (s *Store) Migrate(ctx context.Context) error {
	if err := Migrate(ctx, s.pool); err != nil {
		return err
	}
	rotate, err := config.CredentialReencrypt()
	if err != nil {
		return err
	}
	if err := s.upgradeCredentials(ctx, rotate); err != nil {
		return err
	}
	return s.RefreshPoolBackendIdentities(ctx)
}

func (s *Store) Health(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) Close() {
	s.notifications.close()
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

func (s *Store) GetPool(ctx context.Context, id domain.PoolID) (domain.StoragePool, error) {
	return s.scanPool(s.pool.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE id=$1", id))
}
func (s *Store) GetPoolByName(ctx context.Context, name string) (domain.StoragePool, error) {
	return s.scanPool(s.pool.QueryRow(ctx, "SELECT "+poolColumns+" FROM storage_pools WHERE name=$1", name))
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

	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.StoragePool, error) { return s.scanPool(row) })
}
