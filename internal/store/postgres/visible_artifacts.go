package postgres

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Aggregate only visible assets. Never inherit timestamps or arbitrary shared
// attributes from a newer sibling outside a path-scoped grant.
func (s *Store) BrowseArtifacts(ctx context.Context, repo domain.RepoID, q spi.ArtifactBrowse) ([]domain.Artifact, int64, error) {
	sql := `SELECT c.id,c.namespace,c.name,c.version,a.path,a.created_at,a.updated_at
 FROM artifacts c JOIN assets a ON a.repo_id=c.repo_id AND a.artifact_id=c.id WHERE c.repo_id=$1`
	args := []any{repo}
	if q.Name != "" {
		sql += " AND c.namespace=$2 AND c.name=$3"
		args = append(args, q.Namespace, q.Name)
	} else if q.Query != "" {
		sql += " AND (c.name ILIKE $2 OR c.namespace ILIKE $2 OR (c.namespace || '/' || c.name) ILIKE $2"
		if !q.Group {
			sql += " OR c.version ILIKE $2"
		}
		sql += ")"
		args = append(args, "%"+treeLikeEscape.Replace(q.Query)+"%")
	}
	if q.Allow == nil {
		sql = `SELECT c.id,c.namespace,c.name,c.version,c.attributes,c.created_at,c.updated_at
 FROM artifacts c WHERE c.repo_id=$1 AND c.namespace=$2 AND c.name=$3`
	}
	rows, err := s.readQueries(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, 0, domain.Internal("browse artifacts", err)
	}
	defer rows.Close()
	type group struct{ namespace, name, version string }
	positions := make(map[group]int)
	var list []domain.Artifact
	for rows.Next() {
		a := domain.Artifact{RepoID: repo}
		var path string
		var dest any = &path
		if q.Allow == nil {
			dest = &a.Attributes
		}
		if err := rows.Scan(&a.ID, &a.Namespace, &a.Name, &a.Version, dest, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, 0, domain.Internal("scan visible artifact", err)
		}
		if q.Allow != nil && !q.Allow(path) {
			continue
		}
		key := group{a.Namespace, a.Name, a.Version}
		if q.Group {
			key.version = ""
		}
		if i, found := positions[key]; found {
			prev := list[i]
			if a.UpdatedAt.After(prev.UpdatedAt) || a.UpdatedAt.Equal(prev.UpdatedAt) && a.ID.String() < prev.ID.String() {
				list[i] = a
			}
			if a.ID == prev.ID {
				list[i].CreatedAt = earlier(a.CreatedAt, prev.CreatedAt)
			}
		} else {
			positions[key] = len(list)
			list = append(list, a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, domain.Internal("browse visible artifacts", err)
	}
	slices.SortFunc(list, func(a, b domain.Artifact) int {
		if q.Name != "" {
			if c := q.Presentation.CompareLabels(a.Version, b.Version); c != 0 {
				return c
			}
		}
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
	start := min(q.Offset, len(list))
	return list[start:min(start+q.Limit, len(list))], int64(len(list)), nil
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
