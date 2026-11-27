package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func (s *Store) SearchAssets(ctx context.Context, repositories []domain.RepoID, f spi.AssetSearchFilters, visit func(spi.AssetSearchMatch)) error {
	if len(repositories) == 0 {
		return nil
	}
	query := `
		SELECT a.id, a.repo_id, a.path, a.content_type, a.size_bytes, a.sha256, a.sha1, a.md5, a.created_at, a.updated_at,
		       a.sha512, a.uploader, a.uploader_ip, a.origin, a.download_count, a.last_downloaded_at,
		       COALESCE(c.namespace, ''), COALESCE(c.name, ''), COALESCE(c.version, '')
		FROM assets a
		JOIN repositories r ON r.id = a.repo_id
		LEFT JOIN artifacts c ON c.id = a.artifact_id AND c.repo_id = a.repo_id
		WHERE a.repo_id = ANY($1::uuid[]) AND r.online
	`
	var conditions strings.Builder
	conditions.WriteString(query)
	args := []any{repositories}
	// Separate filtered statements let PostgreSQL use checksum and coordinate indexes
	// with prepared plans as well as on the first request.
	if f.Query != "" {
		conditions.WriteString(`
		  AND (strpos(lower(a.path), lower($2)) > 0 OR strpos(lower(r.name), lower($2)) > 0
		    OR strpos(lower(c.namespace), lower($2)) > 0 OR strpos(lower(c.name), lower($2)) > 0
		    OR strpos(lower(c.version), lower($2)) > 0)
		`)
		args = append(args, f.Query)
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
	conditions.WriteString(" ORDER BY r.name, a.path")
	rows, err := s.pool.Query(ctx, conditions.String(), args...)
	if err != nil {
		return domain.Internal("search assets", err)
	}
	defer rows.Close()
	for rows.Next() {
		var m spi.AssetSearchMatch
		a := &m.Asset
		if err := rows.Scan(&a.ID, &a.RepoID, &a.Path, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5, &a.CreatedAt, &a.UpdatedAt,
			&a.SHA512, &a.Uploader, &a.UploaderIP, &a.Origin, &a.DownloadCount, &a.LastDownloadedAt,
			&m.Namespace, &m.Name, &m.Version); err != nil {
			return domain.Internal("scan asset search result", err)
		}
		visit(m)
	}
	if err := rows.Err(); err != nil {
		return domain.Internal("iterate asset search results", err)
	}
	return nil
}
