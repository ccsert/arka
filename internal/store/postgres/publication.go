package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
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
	store  *Store
	conn   *pgxpool.Conn
	busy   chan struct{}
	cancel context.CancelCauseFunc
	lost   bool
}

var errAdvisorySessionLost = errors.New("database advisory lock session lost")

const publicationCleanupTimeout = 3 * time.Second

type publicationQueryKey struct{}

type publicationCancelWatcher struct {
	defaultHandler, protocolHandler ctxwatch.Handler
	active                          ctxwatch.Handler
}

func (w *publicationCancelWatcher) HandleCancel(ctx context.Context) {
	w.active = w.defaultHandler
	if enabled, _ := ctx.Value(publicationQueryKey{}).(bool); enabled {
		w.active = w.protocolHandler
	}
	w.active.HandleCancel(ctx)
}

func (w *publicationCancelWatcher) HandleUnwatchAfterCancel() {
	w.active.HandleUnwatchAfterCancel()
	w.active = nil
}

func (s *advisoryPublicationSession) transact(ctx context.Context, write func(context.Context, pgx.Tx) error) (err error) {
	select {
	case s.busy <- struct{}{}:
		defer func() { <-s.busy }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.conn == nil {
		return domain.InvalidState("advisory lock session already released")
	}
	if s.lost {
		return errAdvisorySessionLost
	}
	ctx = context.WithValue(ctx, publicationQueryKey{}, true)
	conn := s.conn.Conn()
	var tx pgx.Tx
	defer func() {
		if tx != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), publicationCleanupTimeout)
			_ = tx.Rollback(cleanup)
			cancel()
		}
		if conn.IsClosed() || conn.PgConn().TxStatus() != 'I' {
			s.lost = true
			s.cancel(errAdvisorySessionLost)
			err = errors.Join(err, errAdvisorySessionLost)
		}
	}()
	// pgx can close the connection when BEGIN or COMMIT returns a context
	// error before sending SQL. Give transaction control its own deadline.
	beginCtx, stopBegin := context.WithTimeout(context.WithoutCancel(ctx), publicationCleanupTimeout)
	tx, err = conn.Begin(beginCtx)
	stopBegin()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	err = write(ctx, tx)
	commitCtx, stopCommit := context.WithTimeout(context.WithoutCancel(ctx), publicationCleanupTimeout)
	defer stopCommit()
	// Cancellation observed before the commit decision rolls back. Once
	// admitted, COMMIT must settle independently of the child's cancellation.
	if cause := ctx.Err(); cause != nil {
		return errors.Join(cause, err)
	}
	if err != nil {
		return err
	}
	return tx.Commit(commitCtx)
}

func (s *Store) WithPublication(ctx context.Context, repo domain.RepoID, write func(context.Context) error) error {
	if p, ok := ctx.Value(publicationKey{}).(publication); ok {
		if p.repo != repo || p.store != s {
			return domain.InvalidState("cross-repository publication")
		}
		return write(ctx)
	}
	if session, ok := ctx.Value(advisoryPublicationKey{}).(*advisoryPublicationSession); ok && session.store == s {
		return s.WithAssetWrite(ctx, repo, write)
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
	if p, inPublication := ctx.Value(publicationKey{}).(publication); inPublication {
		if p.repo != repo || p.store != s {
			return domain.InvalidState("cross-repository publication")
		}
	} else if session, ok := ctx.Value(advisoryPublicationKey{}).(*advisoryPublicationSession); ok && session.store == s {
		// Reuse the job's session for the short catalog transaction and leave
		// the pool's spare connection available for queries and heartbeats.
		return session.transact(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return s.WithAssetWrite(context.WithValue(ctx, publicationKey{}, publication{s, repo, tx}), repo, write)
		})
	}
	return s.withRepositoryWrite(ctx, repo, func(tx pgx.Tx, usage lockedRepositoryUsage) error {
		if usage.repoType == domain.RepoTypeHosted && usage.policy == domain.WriteDeny {
			return domain.WritesDenied()
		}
		return write(context.WithValue(ctx, publicationKey{}, publication{s, repo, tx}))
	})
}
