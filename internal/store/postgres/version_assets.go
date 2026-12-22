package postgres

import (
	"cmp"
	"container/heap"
	"context"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

// Keep only offset+limit lightweight keys while applying driver ordering.
// Fetch the selected rows in the same snapshot, never loading file payloads.
type catalogKey struct {
	id                                domain.AssetID
	repo                              domain.RepoID
	format, repository, path, version string
	updated                           time.Time
	role                              spi.AssetRole
	profile                           spi.CatalogPresentation
}

func compareCatalogKeys(a, b catalogKey) int {
	// Distinct version schemes cannot be compared pairwise without breaking transitivity.
	if c := cmp.Compare(a.format, b.format); c != 0 {
		return c
	}
	if c := a.profile.CompareFiles(a.version, b.version, a.path, b.path, a.role, b.role); c != 0 {
		return c
	}
	if c := b.updated.Compare(a.updated); c != 0 {
		return c
	}
	if c := cmp.Compare(a.repository, b.repository); c != 0 {
		return c
	}
	return cmp.Compare(a.path, b.path)
}

type catalogHeap []catalogKey

func (h catalogHeap) Len() int           { return len(h) }
func (h catalogHeap) Less(i, j int) bool { return compareCatalogKeys(h[i], h[j]) > 0 }
func (h catalogHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *catalogHeap) Push(v any)        { *h = append(*h, v.(catalogKey)) }
func (h *catalogHeap) Pop() any          { i := len(*h) - 1; v := (*h)[i]; *h = (*h)[:i]; return v }

func orderedIDs(rows pgx.Rows, profiles map[domain.RepoID]spi.CatalogPresentation, allow func(domain.RepoID, string) bool, limit, offset int) ([]domain.AssetID, int64, error) {
	defer rows.Close()
	var top catalogHeap
	var total int64
	for rows.Next() {
		var k catalogKey
		var override string
		if err := rows.Scan(&k.id, &k.repo, &k.path, &k.updated, &k.version, &override, &k.repository, &k.format); err != nil {
			return nil, 0, err
		}
		if allow != nil && !allow(k.repo, k.path) {
			continue
		}
		total++
		k.profile = profiles[k.repo]
		k.role = k.profile.Role(k.path, override)
		if len(top)-offset < limit {
			heap.Push(&top, k)
		} else if compareCatalogKeys(k, top[0]) < 0 {
			top[0] = k
			heap.Fix(&top, 0)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if len(top) <= offset {
		return nil, total, nil
	}
	slices.SortFunc(top, compareCatalogKeys)
	ids := make([]domain.AssetID, 0, limit)
	for _, k := range top[offset:] {
		ids = append(ids, k.id)
	}
	return ids, total, nil
}

const catalogKeys = "a.id,a.repo_id,a.path,a.updated_at,coalesce(c.version,''),a.role_override"

func (s *Store) ListAssetsByVersion(ctx context.Context, repo domain.RepoID, q spi.AssetBrowse) (items []domain.Asset, total int64, err error) {
	err = s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		tx := s.readQueries(ctx)
		rows, err := tx.Query(ctx, "SELECT "+catalogKeys+",'','' FROM assets a LEFT "+coordinateJoin+
			" WHERE a.repo_id=$1 AND a.path LIKE $2 AND ($3::uuid IS NULL OR a.artifact_id=$3)", repo, treeLikeEscape.Replace(q.Prefix)+"%", q.ArtifactID)
		if err != nil {
			return err
		}
		ids, n, err := orderedIDs(rows, map[domain.RepoID]spi.CatalogPresentation{repo: q.Presentation}, func(_ domain.RepoID, path string) bool { return q.Allow == nil || q.Allow(path) }, q.Limit, q.Offset)
		total = n
		if err != nil || len(ids) == 0 {
			return err
		}
		rows, err = tx.Query(ctx, "SELECT "+assetColumns+" FROM assets WHERE repo_id=$1 AND id=ANY($2::uuid[]) ORDER BY array_position($2::uuid[],id)", repo, ids)
		if err != nil {
			return err
		}
		items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Asset, error) { return scanAsset(row) })
		return err
	})
	if err != nil {
		return nil, 0, domain.Internal("list assets by version", err)
	}
	return
}

func orderedSearch(ctx context.Context, tx readQueries, q assetSearchSQL, req spi.ScopedAssetSearch) (spi.ScopedAssetSearchPage, error) {
	sql := q.with + ", hits AS (" + q.keys() + ") SELECT " + catalogKeys + ",h.repo_name,r.format FROM hits h JOIN assets a ON a.id=h.id JOIN visible r ON r.id=a.repo_id LEFT " + coordinateJoin
	rows, err := tx.Query(ctx, sql, q.args...)
	if err != nil {
		return spi.ScopedAssetSearchPage{}, err
	}
	ids, total, err := orderedIDs(rows, req.Presentations, req.Allow, req.Limit, req.Offset)
	if err != nil {
		return spi.ScopedAssetSearchPage{}, err
	}
	items, err := searchMatchesByID(ctx, tx, ids)
	return spi.ScopedAssetSearchPage{Items: items, Total: total}, err
}
