package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

func (s *Store) ListArtifactComponents(ctx context.Context, repoID domain.RepoID, query string, limit, offset int) ([]domain.Artifact, int64, error) {
	pattern := "%" + treeLikeEscape.Replace(query) + "%"
	const filtered = `repo_id=$1 AND ($2='' OR name ILIKE $3 OR namespace ILIKE $3 OR (namespace || '/' || name) ILIKE $3)`
	const pageSQL = `
		SELECT id,repo_id,namespace,name,version,attributes,created_at,updated_at
		FROM (
			SELECT DISTINCT ON (namespace,name) id,repo_id,namespace,name,version,attributes,created_at,updated_at
			FROM artifacts WHERE ` + filtered + `
			ORDER BY namespace,name,updated_at DESC,id
		) AS component
		ORDER BY updated_at DESC,namespace,name,id LIMIT $4 OFFSET $5
	`
	return s.componentPage(ctx, "SELECT count(*) FROM (SELECT namespace,name FROM artifacts WHERE "+filtered+
		" GROUP BY namespace,name) component", pageSQL, []any{repoID, query, pattern}, limit, offset)
}

func (s *Store) ListArtifactVersions(ctx context.Context, repoID domain.RepoID, namespace, name string, limit, offset int) ([]domain.Artifact, int64, error) {
	const filtered = `c.repo_id=$1 AND c.namespace=$2 AND c.name=$3`
	const pageSQL = `
		SELECT c.id,c.repo_id,c.namespace,c.name,c.version,c.attributes,c.created_at,c.updated_at
		FROM artifacts c ` + packageVersionLateral + `
		WHERE ` + filtered + `
		ORDER BY ` + packageVersionOrder + `,c.updated_at DESC,c.id LIMIT $4 OFFSET $5
	`
	return s.componentPage(ctx, "SELECT count(*) FROM artifacts c WHERE "+filtered, pageSQL, []any{repoID, namespace, name}, limit, offset)
}

func (s *Store) componentPage(ctx context.Context, countSQL, pageSQL string, args []any, limit, offset int) ([]domain.Artifact, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	items := make([]domain.Artifact, 0, limit)
	var total int64
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		db := s.readQueries(ctx)
		if err := db.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
			return domain.Internal("count component results", err)
		}
		rows, err := db.Query(ctx, pageSQL, append(args, limit, offset)...)
		if err != nil {
			return domain.Internal("list component results", err)
		}
		defer rows.Close()
		for rows.Next() {
			var a domain.Artifact
			if err := rows.Scan(&a.ID, &a.RepoID, &a.Namespace, &a.Name, &a.Version, &a.Attributes, &a.CreatedAt, &a.UpdatedAt); err != nil {
				return domain.Internal("scan component results", err)
			}
			items = append(items, a)
		}
		return rows.Err()
	})
	return items, total, err
}
