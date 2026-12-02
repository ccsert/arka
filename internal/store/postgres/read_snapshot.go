package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type snapshotKey struct{}
type readSnapshot struct {
	store *Store
	tx    pgx.Tx
}

type readQueries interface {
	rowQuerier
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func (s *Store) readQueries(ctx context.Context) readQueries {
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		return p.tx
	}
	if snap, ok := ctx.Value(snapshotKey{}).(readSnapshot); ok && snap.store == s {
		return snap.tx
	}
	return s.pool
}

// Keep directory policy, effective grants, candidate paths, and their details
// on the same committed snapshot. Nested reads reuse the already-held session.
func (s *Store) WithReadSnapshot(ctx context.Context, read func(context.Context) error) error {
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		return read(ctx)
	}
	if snap, ok := ctx.Value(snapshotKey{}).(readSnapshot); ok && snap.store == s {
		return read(ctx)
	}
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		return read(context.WithValue(ctx, snapshotKey{}, readSnapshot{s, tx}))
	})
}
