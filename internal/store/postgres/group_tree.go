package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

var _ spi.GroupTreeStore = (*Store)(nil)

func (s *Store) WalkGroupFiles(ctx context.Context, ids []domain.RepoID, prefix string, visit func(string, domain.Asset) error) error {
	if len(ids) == 0 {
		return nil
	}
	keys := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		keys[i] = id.UUID
	}
	rows, err := s.readQueries(ctx).Query(ctx, `
 WITH candidates AS (
  SELECT repo_id,path,size_bytes,updated_at,substring(path FROM char_length($3::text)+1) AS rest
  FROM assets WHERE repo_id=ANY($1::uuid[]) AND path LIKE $2
 )
 SELECT CASE WHEN strpos(rest,'/')>0 THEN 'd:' || split_part(rest,'/',1) ELSE 'f:' || rest END COLLATE "C" AS child,
 repo_id,path,size_bytes,updated_at FROM candidates
 WHERE rest<>'' AND left(rest,1)<>'/' ORDER BY child,path COLLATE "C"`, keys, treeLikeEscape.Replace(prefix)+"%", prefix)
	if err != nil {
		return domain.Internal("list group paths", err)
	}
	defer rows.Close()
	for rows.Next() {
		var a domain.Asset
		var key string
		if err := rows.Scan(&key, &a.RepoID, &a.Path, &a.SizeBytes, &a.UpdatedAt); err != nil {
			return domain.Internal("read group path", err)
		}
		if err := visit(key, a); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return domain.Internal("stream group paths", err)
	}
	return nil
}
