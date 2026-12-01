package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

// Check all pools because two pool records can reference the same backend.
func (s *Store) TrackedGenerationKeys(ctx context.Context, keys []string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
   SELECT storage_key FROM blobs WHERE storage_key IS NOT NULL AND storage_key=ANY($1::text[])
   UNION
   SELECT storage_key FROM pending_blob_deletes WHERE storage_key IS NOT NULL AND storage_key=ANY($1::text[])`, keys)
	if err != nil {
		return nil, domain.Internal("check generation ownership", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, domain.Internal("read generation ownership", err)
	}
	return found, nil
}
