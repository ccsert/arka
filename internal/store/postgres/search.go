package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

const searchColumns = `a.id,a.repo_id,a.path,a.content_type,a.size_bytes,a.sha256,a.sha1,a.md5,a.created_at,a.updated_at,
	a.sha512,a.uploader,a.uploader_ip,a.origin,a.download_count,a.last_downloaded_at,
	coalesce(c.namespace,'') AS namespace,coalesce(c.name,'') AS name,coalesce(c.version,'') AS version,
	r.name AS repo_name,r.format,r.repo_type`

func matchDest(m *spi.AssetSearchMatch) []any {
	a := &m.Asset
	return []any{&a.ID, &a.RepoID, &a.Path, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5, &a.CreatedAt, &a.UpdatedAt,
		&a.SHA512, &a.Uploader, &a.UploaderIP, &a.Origin, &a.DownloadCount, &a.LastDownloadedAt,
		&m.Namespace, &m.Name, &m.Version, &m.Repository.Name, &m.Repository.Format, &m.Repository.Type}
}
func scanSearchMatch(row pgx.CollectableRow) (spi.AssetSearchMatch, error) {
	var m spi.AssetSearchMatch
	err := row.Scan(matchDest(&m)...)
	m.Repository.ID = m.Asset.RepoID
	return m, err
}

func (s *Store) SearchAssets(ctx context.Context, repositories []domain.RepoID, f spi.AssetSearchFilters, visit func(spi.AssetSearchMatch)) error {
	if len(repositories) == 0 {
		return nil
	}
	q := searchByRepository(repositories, f)
	sql := q.with + " " + q.direct(searchColumns) + " ORDER BY r.name,a.path"
	rows, err := s.readQueries(ctx).Query(ctx, sql, q.args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanSearchMatch(rows)
		if err != nil {
			return err
		}
		visit(m)
	}
	return rows.Err()
}

var _ spi.CatalogSearchStore = (*Store)(nil)

func (s *Store) SearchCatalogPage(ctx context.Context, actor domain.Principal, format, repository string, f spi.AssetSearchFilters, limit, offset int) (spi.CatalogSearchPage, error) {
	q := catalogSearch(actor, format, repository, f)
	return s.readSearchPage(ctx, q, limit, offset)
}

func (s *Store) readSearchPage(ctx context.Context, q assetSearchSQL, limit, offset int) (spi.CatalogSearchPage, error) {
	sql := q.fullPage(limit, offset)
	rows, err := s.readQueries(ctx).Query(ctx, sql, q.args...)
	if err != nil {
		return spi.CatalogSearchPage{}, err
	}
	defer rows.Close()
	page := spi.CatalogSearchPage{Items: []spi.AssetSearchMatch{}}
	for rows.Next() {
		var m spi.AssetSearchMatch
		dest := matchDest(&m)
		if rows.RawValues()[0] == nil {
			// LEFT JOIN supplies one header on empty pages. For an empty
			// window the total is NULL; after an OFFSET it is the exact count.
			clear(dest)
			var n *int64
			if err := rows.Scan(append(dest, &n, &page.RequiresPathAuth)...); err != nil {
				return page, err
			}
			if n != nil {
				page.Total = *n
			}
			continue
		}
		if err := rows.Scan(append(dest, &page.Total, &page.RequiresPathAuth)...); err != nil {
			return page, err
		}
		m.Repository.ID = m.Asset.RepoID
		page.Items = append(page.Items, m)
	}
	return page, rows.Err()
}

func (s *Store) SearchAssetsPage(ctx context.Context, repos []domain.RepoID, f spi.AssetSearchFilters, limit, offset int, allowed func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error) {
	if len(repos) == 0 {
		return nil, 0, nil
	}
	q := searchByRepository(repos, f)
	if allowed == nil {
		page, err := s.readSearchPage(ctx, q, limit, offset)
		return page.Items, page.Total, err
	}
	var matches []spi.AssetSearchMatch
	var total int64
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		matches, total, err = scopedSearchPage(ctx, s.readQueries(ctx), q, limit, offset, allowed)
		return err
	})
	return matches, total, err
}

func scopedSearchPage(ctx context.Context, tx readQueries, q assetSearchSQL, limit, offset int, allowed func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error) {
	sql := q.with + " SELECT id,repo_id,path FROM (" + q.keys() + ") hits ORDER BY repo_name,path"
	rows, err := tx.Query(ctx, sql, q.args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var total int64
	ids := make([]domain.AssetID, 0, limit)
	for rows.Next() {
		var id domain.AssetID
		var repo domain.RepoID
		var path string
		if err := rows.Scan(&id, &repo, &path); err != nil {
			return nil, 0, err
		}
		if allowed(repo, path) {
			if total >= int64(offset) && len(ids) < limit {
				ids = append(ids, id)
			}
			total++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 {
		return nil, total, nil
	}
	rows, err = tx.Query(ctx, "SELECT "+searchColumns+` FROM unnest($1::uuid[]) WITH ORDINALITY AS page(id,ordinal)
		JOIN assets a ON a.id=page.id JOIN repositories r ON r.id=a.repo_id LEFT `+coordinateJoin+` ORDER BY page.ordinal`, ids)
	if err != nil {
		return nil, 0, err
	}
	matches, err := pgx.CollectRows(rows, scanSearchMatch)
	return matches, total, err
}
