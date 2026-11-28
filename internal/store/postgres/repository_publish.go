package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Store) CreateRepositoryPublishToken(ctx context.Context, token domain.APIToken) error {
	// Keep spent nonces for longer than the proof's entire replay window.
	_, err := s.pool.Exec(ctx, `DELETE FROM api_tokens WHERE user_id=$1 AND starts_with(token_prefix, $2)
		AND expires_at < NOW() - interval '20 minutes'`, token.UserID, domain.RepositoryPublishTokenPrefix+"_")
	if err != nil {
		return domain.Internal("prune expired publication tokens", err)
	}
	result, err := s.pool.Exec(ctx, `INSERT INTO api_tokens (id, user_id, name, token_prefix, token_hash, scopes, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (id) DO NOTHING`,
		token.ID, token.UserID, token.Name, token.TokenPrefix, token.TokenHash, token.Scopes, token.ExpiresAt)
	if err != nil {
		return domain.Internal("issue repository publication token", err)
	}
	if result.RowsAffected() == 0 {
		return domain.Unauthorized("publication proof already used")
	}
	return nil
}
