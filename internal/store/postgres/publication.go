package postgres

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

type publicationKey struct{}
type publication struct {
	store *Store
	repo  domain.RepoID
	tx    pgx.Tx
}

func (s *Store) WithPublication(ctx context.Context, repo domain.RepoID, write func(context.Context) error) error {
	if p, ok := ctx.Value(publicationKey{}).(publication); ok {
		if p.repo != repo || p.store != s {
			return domain.InvalidState("cross-repository publication")
		}
		return write(ctx)
	}
	// Kernel callbacks also consult authorization, pool configuration and blob records.
	if cap(s.advisorySlots) == 0 {
		return domain.InvalidState("publication requires two database connections")
	}
	select {
	case s.advisorySlots <- struct{}{}:
		defer func() { <-s.advisorySlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return s.WithAssetWrite(ctx, repo, write)
}

// WithAssetWrite needs no spare connection: the blob is already registered, and
// coordinate, policy, quota and asset rows all use the transaction below.
func (s *Store) WithAssetWrite(ctx context.Context, repo domain.RepoID, write func(context.Context) error) error {
	return s.withRepositoryWrite(ctx, repo, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.repoType == domain.RepoTypeHosted && usage.policy == domain.WriteDeny {
			return domain.WritesDenied()
		}
		return write(context.WithValue(ctx, publicationKey{}, publication{s, repo, tx}))
	})
}
