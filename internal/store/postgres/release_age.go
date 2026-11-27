package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

func (s *Store) GetReleaseTime(ctx context.Context, repo domain.RepoID, origin, key string) (time.Time, bool, error) {
	var published time.Time
	originHash, keyHash := sha256.Sum256([]byte(origin)), sha256.Sum256([]byte(key))
	err := s.readQueries(ctx).QueryRow(ctx, `
		SELECT published_at FROM release_age_evidence
		WHERE repo_id=$1 AND upstream_url_sha256=$2 AND evidence_key_sha256=$3
		  AND verified_at > statement_timestamp() - interval '6 hours'`,
		repo, originHash[:], keyHash[:]).Scan(&published)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, domain.StorageError("read release age evidence", err)
	}
	return published, true, nil
}

func (s *Store) PutReleaseTime(ctx context.Context, repo domain.RepoID, origin, key string, published time.Time) error {
	originHash, keyHash := sha256.Sum256([]byte(origin)), sha256.Sum256([]byte(key))
	_, err := s.pool.Exec(ctx, `
		INSERT INTO release_age_evidence(repo_id, upstream_url_sha256, evidence_key_sha256, published_at)
		VALUES($1,$2,$3,$4)
		ON CONFLICT(repo_id, upstream_url_sha256, evidence_key_sha256)
		DO UPDATE SET published_at=excluded.published_at, verified_at=excluded.verified_at
		WHERE release_age_evidence.verified_at <= excluded.verified_at - interval '6 hours'`,
		repo, originHash[:], keyHash[:], published)
	if err != nil {
		return domain.StorageError("store release age evidence", err)
	}
	return nil
}
