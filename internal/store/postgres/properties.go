package postgres

import (
	"context"
	"errors"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.BuildStore = (*Store)(nil)

func (s *Store) writeQueries(ctx context.Context) rowExecer {
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		return p.tx
	}
	return s.pool
}

func readProperties(ctx context.Context, db readQueries, sql string, id any) ([]domain.PropertyEntry, error) {
	rows, err := db.Query(ctx, sql, id)
	if err != nil {
		return nil, domain.Internal("read properties", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (e domain.PropertyEntry, err error) {
		err = row.Scan(&e.Key, &e.Value)
		return
	})
}

func (s *Store) ListAssetProperties(ctx context.Context, id domain.AssetID) ([]domain.PropertyEntry, error) {
	return readProperties(ctx, s.readQueries(ctx), "SELECT prop_key,prop_value FROM asset_properties WHERE asset_id=$1 ORDER BY prop_key", id)
}

func (s *Store) SaveAssetProperties(ctx context.Context, id domain.AssetID, entries []domain.PropertyEntry, replace bool) (items []domain.PropertyEntry, err error) {
	if err := domain.ValidateProperties(entries); err != nil {
		return nil, err
	}
	err = s.withPropertyWrite(ctx, id, func(ctx context.Context, tx pgx.Tx) error {
		if replace {
			if _, err := tx.Exec(ctx, "DELETE FROM asset_properties WHERE asset_id=$1", id); err != nil {
				return domain.Internal("replace asset properties", err)
			}
		}
		for _, e := range entries {
			if _, err := tx.Exec(ctx, `
				INSERT INTO asset_properties (asset_id,prop_key,prop_value) VALUES ($1,$2,$3)
				ON CONFLICT (asset_id,prop_key) DO UPDATE SET prop_value=EXCLUDED.prop_value,updated_at=NOW()
			`, id, e.Key, e.Value); err != nil {
				return domain.Internal("write asset property", err)
			}
		}
		var err error
		items, err = s.ListAssetProperties(ctx, id)
		if err != nil {
			return err
		}
		if len(items) > domain.MaxProperties {
			return domain.InvalidInput("at most 64 properties are allowed per asset")
		}
		return nil
	})
	return items, err
}

func (s *Store) DeleteAssetProperty(ctx context.Context, id domain.AssetID, key string) error {
	return s.withPropertyWrite(ctx, id, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM asset_properties WHERE asset_id=$1 AND prop_key=$2", id, key)
		if err != nil {
			return domain.Internal("delete asset property", err)
		}
		if tag.RowsAffected() == 0 {
			return domain.NotFound("asset property not found")
		}
		return nil
	})
}

func (s *Store) withPropertyWrite(ctx context.Context, id domain.AssetID, write func(context.Context, pgx.Tx) error) error {
	run := func(ctx context.Context, tx pgx.Tx) error {
		var locked domain.AssetID
		err := tx.QueryRow(ctx, "SELECT id FROM assets WHERE id=$1 FOR NO KEY UPDATE", id).Scan(&locked)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.NotFound("asset not found")
		}
		if err != nil {
			return domain.Internal("lock asset properties", err)
		}
		return write(ctx, tx)
	}
	if p, ok := ctx.Value(publicationKey{}).(publication); ok && p.store == s {
		return run(ctx, p.tx)
	}
	return s.WithBuildWrite(ctx, nil, domain.RepoID{}, func(ctx context.Context) error {
		return run(ctx, ctx.Value(publicationKey{}).(publication).tx)
	})
}

func propertyPredicates(entries []domain.PropertyEntry, table, column, owner string, arg func(any) string) []string {
	clauses := make([]string, 0, len(entries))
	for _, e := range entries {
		key, value := arg(e.Key), arg(e.Value)
		size := "octet_length(p.prop_value) <= 2400"
		if len(e.Value) > 2400 {
			size = "octet_length(p.prop_value) > 2400 AND md5(p.prop_value)=md5(" + value + ")"
		}
		clauses = append(clauses, "EXISTS (SELECT 1 FROM "+table+" p WHERE p."+column+"="+owner+
			" AND p.prop_key="+key+" AND p.prop_value="+value+" AND "+size+")")
	}
	return clauses
}
