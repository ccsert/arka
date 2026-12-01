package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type publicationKey struct{}
type publication struct {
	store *Store
	repo  domain.RepoID
	tx    pgx.Tx
}

type advisoryPublicationKey struct{}
type advisoryPublicationSession struct {
	store *Store
	conn  *pgxpool.Conn
	busy  chan struct{}
}

func (s *Store) WithPublication(ctx context.Context, repo domain.RepoID, write func(context.Context) error) error {
	if p, ok := ctx.Value(publicationKey{}).(publication); ok {
		if p.repo != repo || p.store != s {
			return domain.InvalidState("cross-repository publication")
		}
		return write(ctx)
	}
	if session, ok := ctx.Value(advisoryPublicationKey{}).(*advisoryPublicationSession); ok && session.store == s {
		// A transaction can use the advisory lock's connection without releasing
		// that session lock or consuming the pool's spare callback connection.
		select {
		case session.busy <- struct{}{}:
			defer func() { <-session.busy }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if session.conn == nil {
			return domain.InvalidState("advisory lock session already released")
		}
		return pgx.BeginFunc(ctx, session.conn, func(tx pgx.Tx) error {
			return s.WithAssetWrite(context.WithValue(ctx, publicationKey{}, publication{s, repo, tx}), repo, write)
		})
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

// Writes participating in a publication already own the repository lock.
// Independent migration batches may be waiting on it and cannot accept them.
type publicationAwareMigrationWrites struct {
	writeGroups[domain.RepoID, *migrationWrite]
}

func (g *publicationAwareMigrationWrites) run(repo domain.RepoID, w *migrationWrite, flush func([]*migrationWrite)) {
	if p, ok := w.ctx.Value(publicationKey{}).(publication); ok && p.repo == repo {
		flush([]*migrationWrite{w})
		return
	}
	g.writeGroups.run(repo, w, flush)
}

func (s *Store) RetentionRevision(ctx context.Context, repo domain.RepoID) (int64, error) {
	var revision int64
	err := s.readQueries(ctx).QueryRow(ctx, "SELECT retention_revision FROM repositories WHERE id=$1", repo).Scan(&revision)
	return revision, err
}

// WithAssetWrite needs no spare connection: the blob is already registered, and
// coordinate, policy, quota and asset rows all use the transaction below.
func (s *Store) WithAssetWrite(ctx context.Context, repo domain.RepoID, write func(context.Context) error) error {
	return s.withRepositoryWrite(ctx, repo, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.repoType == domain.RepoTypeHosted && usage.policy == domain.WriteDeny {
			return domain.WritesDenied()
		}
		if err := setPublicationEventMetadata(ctx, tx); err != nil {
			return err
		}
		return write(context.WithValue(ctx, publicationKey{}, publication{s, repo, tx}))
	})
}
