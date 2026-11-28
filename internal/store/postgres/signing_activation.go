package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) ActivateRepositorySigningKey(ctx context.Context, id domain.SigningKeyID) (domain.SigningKey, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.SigningKey{}, domain.Internal("begin signing key activation", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var repo domain.RepoID
	err = tx.QueryRow(ctx, `SELECT r.id FROM signing_keys k JOIN repositories r ON r.id=k.repo_id
		WHERE k.id=$1 FOR NO KEY UPDATE OF r`, id).Scan(&repo)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SigningKey{}, domain.NotFound("repository signing key not found")
	}
	if err != nil {
		return domain.SigningKey{}, securityRowError("lock repository signing keys", err)
	}
	_, err = tx.Exec(ctx, `UPDATE signing_keys SET enabled=FALSE,updated_at=NOW()
		WHERE repo_id=$1 AND enabled AND id<>$2`, repo, id)
	if err != nil {
		return domain.SigningKey{}, securityRowError("retire previous signing key", err)
	}
	key, err := readSigningKey(tx.QueryRow(ctx, `UPDATE signing_keys
		SET updated_at=CASE WHEN enabled THEN updated_at ELSE NOW() END,enabled=TRUE WHERE id=$1 AND repo_id=$2
		RETURNING id,name,repo_id,algorithm,fingerprint,key_id,public_key_armored,
		CASE WHEN private_key_pem='' THEN '' ELSE 'present' END,enabled,created_at,updated_at`, id, repo))
	if err != nil {
		return domain.SigningKey{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.SigningKey{}, domain.Internal("commit signing key activation", err)
	}
	return key, nil
}
