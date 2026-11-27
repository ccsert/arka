package postgres

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// ConsumeOIDCNonce arbitrates callbacks across replicas. Both admission and expiry
// use the database clock, so a slower application replica cannot reuse a purged nonce.
func (s *Store) ConsumeOIDCNonce(ctx context.Context, digest [32]byte, expires time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
        WITH expired AS (
            SELECT nonce_digest FROM oidc_nonces
            WHERE expires_at <= statement_timestamp()
            ORDER BY expires_at LIMIT 128 FOR UPDATE SKIP LOCKED
        ), purged AS (
            DELETE FROM oidc_nonces n USING expired e WHERE n.nonce_digest = e.nonce_digest
        )
        INSERT INTO oidc_nonces(nonce_digest, expires_at)
        SELECT $1, $2::timestamptz WHERE $2::timestamptz > statement_timestamp()
        ON CONFLICT (nonce_digest) DO NOTHING`, digest[:], expires)
	if err != nil {
		return false, domain.StorageError("consume oidc login nonce", err)
	}
	return tag.RowsAffected() == 1, nil
}
