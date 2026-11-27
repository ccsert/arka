package postgres

import (
	"context"
	"errors"
	"github.com/ccsert/arka/internal/domain"
	"github.com/jackc/pgx/v5"
)

const selectorColumns = "id,name,description,expression,created_at,updated_at"

func scanSelector(row pgx.Row) (domain.ContentSelector, error) {
	var s domain.ContentSelector
	err := row.Scan(&s.ID, &s.Name, &s.Description, &s.Expression, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = domain.NotFound("content selector not found")
	}
	if isUniqueViolation(err) {
		err = domain.Conflict("content selector name already exists")
	}
	return s, err
}
func (s *Store) ListContentSelectors(ctx context.Context) ([]domain.ContentSelector, error) {
	rows, err := s.readQueries(ctx).Query(ctx, "SELECT "+selectorColumns+" FROM content_selectors ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.ContentSelector, error) { return scanSelector(row) })
}
func (s *Store) GetContentSelector(ctx context.Context, id domain.SelectorID) (domain.ContentSelector, error) {
	return scanSelector(s.readQueries(ctx).QueryRow(ctx, "SELECT "+selectorColumns+" FROM content_selectors WHERE id=$1", id))
}
func (s *Store) SaveContentSelector(ctx context.Context, v domain.ContentSelector, authorize func(context.Context, domain.RepoID) error) (domain.ContentSelector, error) {
	if v.ID.IsZero() {
		v.ID = domain.NewSelectorID()
		return scanSelector(s.pool.QueryRow(ctx, "INSERT INTO content_selectors(id,name,description,expression) VALUES($1,$2,$3,$4) RETURNING "+selectorColumns, v.ID, v.Name, v.Description, v.Expression))
	}
	var out domain.ContentSelector
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var previous string
		err := tx.QueryRow(ctx, "SELECT expression FROM content_selectors WHERE id=$1 FOR UPDATE", v.ID).Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("content selector not found")
		}
		if err != nil {
			return err
		}
		if previous != v.Expression {
			rows, err := tx.Query(ctx, "SELECT DISTINCT repo_id FROM repository_grants WHERE selector_id=$1", v.ID)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[domain.RepoID])
			if err != nil {
				return err
			}
			txctx := context.WithValue(ctx, snapshotKey{}, readSnapshot{s, tx})
			for _, id := range ids {
				if err := authorize(txctx, id); err != nil {
					return err
				}
			}
		}
		out, err = scanSelector(tx.QueryRow(ctx, "UPDATE content_selectors SET name=$2,description=$3,expression=$4,updated_at=now() WHERE id=$1 RETURNING "+selectorColumns, v.ID, v.Name, v.Description, v.Expression))
		return err
	})
	return out, err
}
func (s *Store) DeleteContentSelector(ctx context.Context, id domain.SelectorID) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM content_selectors WHERE id=$1", id)
	if isForeignKeyViolation(err) {
		return domain.Conflict("content selector is referenced by repository grants")
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.NotFound("content selector not found")
	}
	return nil
}
func (s *Store) SelectorCandidates(ctx context.Context, repo domain.RepoID) ([]domain.SelectorAsset, bool, error) {
	q := s.readQueries(ctx)
	var count int64
	if err := q.QueryRow(ctx, "SELECT asset_count FROM repositories WHERE id=$1", repo).Scan(&count); err != nil {
		return nil, false, err
	}
	const limit = 10000
	rows, err := q.Query(ctx, "SELECT id,path FROM assets WHERE repo_id=$1 ORDER BY path LIMIT $2", repo, limit)
	if err != nil {
		return nil, false, err
	}
	assets, err := pgx.CollectRows(rows, pgx.RowToStructByPos[domain.SelectorAsset])
	return assets, count <= limit, err
}
