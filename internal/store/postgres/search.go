package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

const searchDetails = `
		SELECT a.id, a.repo_id, a.path, a.content_type, a.size_bytes, a.sha256, a.sha1, a.md5, a.created_at, a.updated_at,
		       a.sha512, a.uploader, a.uploader_ip, a.origin, a.download_count, a.last_downloaded_at,
		       COALESCE(c.namespace, ''), COALESCE(c.name, ''), COALESCE(c.version, '')
`
const searchFrom = `		FROM assets a
		JOIN repositories r ON r.id = a.repo_id
		LEFT JOIN artifacts c ON c.id = a.artifact_id AND c.repo_id = a.repo_id
		WHERE a.repo_id = ANY($1::uuid[]) AND r.online`
const searchOrder = " ORDER BY r.name,a.path"

func searchPredicate(repositories []domain.RepoID, f spi.AssetSearchFilters) (string, []any) {
	var conditions strings.Builder
	conditions.WriteString(searchFrom)
	args := []any{repositories}
	// Separate filtered statements let PostgreSQL use checksum and coordinate indexes
	// with prepared plans as well as on the first request.
	if f.Query != "" {
		conditions.WriteString(`
		  AND a.id IN (
		    SELECT id FROM assets WHERE repo_id=ANY($1::uuid[]) AND lower(path) LIKE lower($2)
		    UNION ALL
		    SELECT ra.id FROM repositories rr JOIN assets ra ON ra.repo_id=rr.id
		    WHERE rr.id=ANY($1::uuid[]) AND lower(rr.name) LIKE lower($2)
		    UNION ALL
		    SELECT ca.id FROM artifacts cc JOIN assets ca ON ca.artifact_id=cc.id AND ca.repo_id=cc.repo_id
		    WHERE cc.repo_id=ANY($1::uuid[]) AND (lower(cc.namespace) LIKE lower($2)
		      OR lower(cc.name) LIKE lower($2) OR lower(cc.version) LIKE lower($2))
		  )
		`)
		args = append(args, "%"+treeLikeEscape.Replace(f.Query)+"%")
	}
	for _, filter := range []struct{ column, value string }{
		{"c.namespace", f.Namespace}, {"c.name", f.Name}, {"c.version", f.Version},
		{"a.sha256", f.SHA256}, {"a.sha1", f.SHA1}, {"a.md5", f.MD5},
	} {
		if filter.value != "" {
			args = append(args, filter.value)
			fmt.Fprintf(&conditions, " AND %s = $%d", filter.column, len(args))
		}
	}
	return conditions.String(), args
}

func scanSearchMatch(row pgx.CollectableRow) (spi.AssetSearchMatch, error) {
	var m spi.AssetSearchMatch
	a := &m.Asset
	err := row.Scan(&a.ID, &a.RepoID, &a.Path, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5, &a.CreatedAt, &a.UpdatedAt,
		&a.SHA512, &a.Uploader, &a.UploaderIP, &a.Origin, &a.DownloadCount, &a.LastDownloadedAt,
		&m.Namespace, &m.Name, &m.Version)
	return m, err
}

func (s *Store) SearchAssets(ctx context.Context, repositories []domain.RepoID, f spi.AssetSearchFilters, visit func(spi.AssetSearchMatch)) error {
	if len(repositories) == 0 {
		return nil
	}
	where, args := searchPredicate(repositories, f)
	rows, err := s.pool.Query(ctx, searchDetails+where+searchOrder, args...)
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

func (s *Store) SearchAssetsPage(ctx context.Context, repos []domain.RepoID, f spi.AssetSearchFilters, limit, offset int, allowed func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error) {
	if len(repos) == 0 {
		return nil, 0, nil
	}
	var matches []spi.AssetSearchMatch
	var total int64
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		matches, total, err = searchAssetPage(ctx, s.readQueries(ctx), repos, f, limit, offset, allowed)
		return err
	})
	return matches, total, err
}

func searchAssetPage(ctx context.Context, tx readQueries, repos []domain.RepoID, f spi.AssetSearchFilters, limit, offset int, allowed func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error) {
	where, args := searchPredicate(repos, f)
	var total int64
	query := "SELECT a.id,a.repo_id,a.path" + where + searchOrder
	if allowed == nil {
		if err := tx.QueryRow(ctx, "SELECT count(*)"+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
		query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		args = append(args, limit, offset)
	}
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]domain.AssetID, 0, limit)
	for rows.Next() {
		var id domain.AssetID
		var repo domain.RepoID
		var path string
		if err := rows.Scan(&id, &repo, &path); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if allowed != nil {
			if !allowed(repo, path) {
				continue
			}
			total++
			if total <= int64(offset) || len(ids) >= limit {
				continue
			}
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var matches []spi.AssetSearchMatch
	if len(ids) > 0 {
		rows, err := tx.Query(ctx, searchDetails+` FROM unnest($1::uuid[]) WITH ORDINALITY AS page(id,ordinal)
			JOIN assets a ON a.id=page.id LEFT JOIN artifacts c ON c.id=a.artifact_id AND c.repo_id=a.repo_id
			ORDER BY page.ordinal`, ids)
		if err != nil {
			return nil, 0, err
		}
		matches, err = pgx.CollectRows(rows, scanSearchMatch)
		if err != nil {
			return nil, 0, err
		}
	}
	return matches, total, nil
}
