package postgres

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.ScopedOverviewStore = (*Store)(nil)

// Keep full repositories in SQL. Only candidate paths from scoped repositories
// cross the authorization boundary. Count each visible version and blob once,
// even when a blob is shared between full and partial grants.
func (s *Store) ScopedOverviewStats(ctx context.Context, whole []domain.RepoID, scoped []spi.AssetSearchScope, allow func(domain.RepoID, string) bool) (spi.OverviewStats, error) {
	var stats spi.OverviewStats
	if len(whole)+len(scoped) == 0 {
		return stats, nil
	}
	if len(scoped) > 0 && allow == nil {
		return stats, domain.InvalidState("scoped overview requires path authorization")
	}
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var selected []domain.AssetID
		if len(scoped) > 0 {
			ids := make([]domain.RepoID, len(scoped))
			for i, r := range scoped {
				ids[i] = r.Repository
			}
			q := searchByRepository(ids, spi.AssetSearchFilters{})
			q.restrictPaths(scoped)
			sql := q.with + " SELECT a.repo_id,a.id,a.path" + searchBase
			if q.pathFilter != "" {
				sql += " WHERE " + q.pathFilter
			}
			rows, err := s.readQueries(ctx).Query(ctx, sql, q.args...)
			if err != nil {
				return domain.Internal("list scoped overview candidates", err)
			}
			defer rows.Close()
			for rows.Next() {
				var repo domain.RepoID
				var id domain.AssetID
				var path string
				if err := rows.Scan(&repo, &id, &path); err != nil {
					return domain.Internal("read scoped overview candidate", err)
				}
				if allow(repo, path) {
					selected = append(selected, id)
				}
			}
			if err := rows.Err(); err != nil {
				return domain.Internal("iterate scoped overview candidates", err)
			}
		}
		err := s.readQueries(ctx).QueryRow(ctx, `
   WITH readable AS (
    SELECT artifact_id,blob_id FROM assets WHERE repo_id=ANY($1::uuid[])
    UNION ALL
    SELECT artifact_id,blob_id FROM assets WHERE id=ANY($2::uuid[])
   ), usage AS (
    SELECT count(*) AS assets,count(DISTINCT artifact_id) AS artifacts FROM readable
   ), storage AS (
    SELECT count(*) AS blobs,coalesce(sum(size_bytes),0) AS bytes FROM blobs
    WHERE id IN (SELECT blob_id FROM readable)
   )
   SELECT assets,artifacts,blobs,bytes FROM usage CROSS JOIN storage`, whole, selected).Scan(&stats.Assets, &stats.Artifacts, &stats.UniqueBlobs, &stats.TotalBytes)
		if err != nil {
			return domain.Internal("aggregate scoped overview", err)
		}
		stats.Repositories = int64(len(whole) + len(scoped))
		return nil
	})
	return stats, err
}
