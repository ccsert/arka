package postgres

import (
	"bytes"
	"compress/flate"
	"context"
	"io"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

const searchColumns = `a.id,a.repo_id,a.path,a.role_override,a.content_type,a.size_bytes,a.sha256,a.sha1,a.md5,a.created_at,a.updated_at,
	a.sha512,a.uploader,a.uploader_ip,a.origin,a.download_count,a.last_downloaded_at,
	coalesce(c.namespace,'') AS namespace,coalesce(c.name,'') AS name,coalesce(c.version,'') AS version,
	r.name AS repo_name,r.format,r.repo_type`

func matchDest(m *spi.AssetSearchMatch) []any {
	a := &m.Asset
	return []any{&a.ID, &a.RepoID, &a.Path, &a.RoleOverride, &a.ContentType, &a.SizeBytes, &a.SHA256, &a.SHA1, &a.MD5, &a.CreatedAt, &a.UpdatedAt,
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

func (s *Store) SearchScopedAssetsPage(ctx context.Context, req spi.ScopedAssetSearch) (spi.ScopedAssetSearchPage, error) {
	var page spi.ScopedAssetSearchPage
	err := s.WithReadSnapshot(ctx, func(ctx context.Context) error {
		var err error
		page, err = s.searchScopedAssetsPage(ctx, req)
		return err
	})
	return page, err
}

func (s *Store) searchScopedAssetsPage(ctx context.Context, req spi.ScopedAssetSearch) (spi.ScopedAssetSearchPage, error) {
	if req.Allow == nil && slices.ContainsFunc(req.Scopes, func(scope spi.AssetSearchScope) bool { return len(scope.Paths) != 0 }) {
		return spi.ScopedAssetSearchPage{}, domain.InvalidState("scoped search requires path authorization")
	}
	if req.Bounded {
		return s.boundedSearchPage(ctx, req)
	}
	ids := make([]domain.RepoID, 0, len(req.Scopes))
	for _, scope := range req.Scopes {
		ids = append(ids, scope.Repository)
	}
	if len(ids) == 0 {
		return spi.ScopedAssetSearchPage{}, nil
	}
	q := searchByRepository(ids, req.Filters)
	if req.Filters.VersionFirst && req.Presentations != nil {
		q.restrictPaths(req.Scopes)
		return orderedSearch(ctx, s.readQueries(ctx), q, req)
	}
	if req.Allow == nil {
		page, err := s.readSearchPage(ctx, q, req.Limit, req.Offset)
		return spi.ScopedAssetSearchPage{Items: page.Items, Total: page.Total}, err
	}
	q.restrictPaths(req.Scopes)
	items, total, err := scopedSearchPage(ctx, s.readQueries(ctx), q, req.Limit, req.Offset, req.Allow)
	return spi.ScopedAssetSearchPage{Items: items, Total: total}, err
}

type searchPosition struct {
	repo domain.RepoID
	path string
}

const (
	searchCursorMaxLength = 8192
	searchCursorPathBytes = 4096
	searchCursorPayload   = 1 + 16 + searchCursorPathBytes
)

func (s *Store) sealSearchCursor(scope string, pos searchPosition) (string, error) {
	var payload [searchCursorPayload]byte
	copy(payload[1:17], pos.repo.UUID[:])
	path := []byte(pos.path)
	if len(path) >= searchCursorPathBytes {
		// The indexed path may be larger on disk when PostgreSQL can compress it.
		var compressed bytes.Buffer
		w, err := flate.NewWriter(&compressed, flate.BestSpeed)
		if err != nil {
			return "", err
		}
		if _, err := w.Write(path); err != nil {
			return "", err
		}
		if err := w.Close(); err != nil {
			return "", err
		}
		payload[0] = 1
		path = compressed.Bytes()
	}
	if len(path) >= searchCursorPathBytes {
		return "", domain.InvalidState("search position exceeds cursor capacity")
	}
	copy(payload[17:], path)
	return s.keys.Seal(scope, string(payload[:])), nil
}

func (s *Store) openSearchCursor(scope, cursor string) (searchPosition, error) {
	if cursor == "" {
		return searchPosition{}, nil
	}
	invalid := domain.InvalidInput("invalid search cursor")
	if len(cursor) > searchCursorMaxLength {
		return searchPosition{}, invalid
	}
	plain, key, err := s.keys.OpenStrict(scope, cursor)
	if err != nil || key == "" || len(plain) != searchCursorPayload {
		return searchPosition{}, invalid
	}
	var pos searchPosition
	copy(pos.repo.UUID[:], plain[1:17])
	if pos.repo.IsZero() {
		return searchPosition{}, invalid
	}
	switch plain[0] {
	case 0:
		pos.path = strings.TrimRight(plain[17:], "\x00")
	case 1:
		r := flate.NewReader(strings.NewReader(plain[17:]))
		defer r.Close()
		const maxPath = 1 << 20
		path, err := io.ReadAll(io.LimitReader(r, maxPath+1))
		if err != nil || len(path) > maxPath {
			return searchPosition{}, invalid
		}
		pos.path = string(path)
	default:
		return searchPosition{}, invalid
	}
	return pos, nil
}

func (s *Store) boundedSearchPage(ctx context.Context, req spi.ScopedAssetSearch) (spi.ScopedAssetSearchPage, error) {
	pos, err := s.openSearchCursor(req.CursorScope, req.Cursor)
	if err != nil {
		return spi.ScopedAssetSearchPage{}, err
	}
	scopes := slices.Clone(req.Scopes)
	slices.SortFunc(scopes, func(a, b spi.AssetSearchScope) int {
		return bytes.Compare(a.Repository.UUID[:], b.Repository.UUID[:])
	})
	// Charge an empty repository probe as well as each examined asset. Both
	// the number of indexed windows and the number of rows are bounded.
	budget := max(128, 4*req.Limit)
	ids := make([]domain.AssetID, 0, req.Limit)
	var next string
	for i, scope := range scopes {
		repo := scope.Repository
		if bytes.Compare(repo.UUID[:], pos.repo.UUID[:]) < 0 {
			continue
		}
		window, err := s.searchCandidateWindow(ctx, req.Filters, scope, pos, budget+1)
		if err != nil {
			return spi.ScopedAssetSearchPage{}, err
		}
		consumed := 0
		// Advance at the last examined candidate even when all were rejected.
		// The encrypted cursor never exposes that candidate's repository or path.
		for _, candidate := range window {
			if consumed == budget || len(ids) == req.Limit {
				break
			}
			pos = searchPosition{repo: repo, path: candidate.path}
			consumed++
			if candidate.matches && (req.Allow == nil || req.Allow(repo, candidate.path)) {
				ids = append(ids, candidate.id)
			}
		}
		budget -= max(1, consumed)
		if consumed < len(window) || (budget == 0 || len(ids) == req.Limit) && i+1 < len(scopes) {
			if consumed == 0 {
				// An empty probe can exhaust the budget; resume before any
				// asset in the next repository via the previous position.
				next, err = s.sealSearchCursor(req.CursorScope, searchPosition{repo: repo})
			} else {
				next, err = s.sealSearchCursor(req.CursorScope, pos)
			}
			if err != nil {
				return spi.ScopedAssetSearchPage{}, err
			}
			break
		}
	}
	items, err := searchMatchesByID(ctx, s.readQueries(ctx), ids)
	return spi.ScopedAssetSearchPage{Items: items, Total: int64(len(items)), NextCursor: next}, err
}

type searchCandidate struct {
	id      domain.AssetID
	path    string
	matches bool
}

func (s *Store) searchCandidateWindow(ctx context.Context, filters spi.AssetSearchFilters, scope spi.AssetSearchScope, pos searchPosition, limit int) ([]searchCandidate, error) {
	sql, args := searchCandidateSQL(filters, scope, pos, limit)
	rows, err := s.readQueries(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (searchCandidate, error) {
		var candidate searchCandidate
		err := row.Scan(&candidate.id, &candidate.path, &candidate.matches)
		return candidate, err
	})
}

func searchCandidateSQL(filters spi.AssetSearchFilters, scope spi.AssetSearchScope, pos searchPosition, limit int) (string, []any) {
	q := searchByRepository([]domain.RepoID{scope.Repository}, filters)
	q.restrictPaths([]spi.AssetSearchScope{scope})
	window := "SELECT a.* FROM assets a JOIN visible r ON r.id=a.repo_id"
	var conditions []string
	if q.pathFilter != "" {
		conditions = append(conditions, q.pathFilter)
	}
	if pos.repo == scope.Repository {
		conditions = append(conditions, "a.path>"+q.arg(pos.path))
	}
	if len(conditions) > 0 {
		window += " WHERE " + strings.Join(conditions, " AND ")
	}
	window += " ORDER BY a.path LIMIT " + q.arg(limit)
	q.source = "candidates"
	q.pathFilter = ""
	matches := q.direct("a.id")
	return q.with + ", candidates AS MATERIALIZED (" + window +
		") SELECT a.id,a.path,m.id IS NOT NULL FROM candidates a LEFT JOIN (" + matches + ") m ON m.id=a.id ORDER BY a.path", q.args
}

func scopedSearchPage(ctx context.Context, tx readQueries, q assetSearchSQL, limit, offset int, allowed func(domain.RepoID, string) bool) ([]spi.AssetSearchMatch, int64, error) {
	keys := q.keys()
	order := "repo_name,path"
	if q.filters.Files != nil {
		order = "updated_at DESC,path"
	}
	sql := q.with + " SELECT id,repo_id,path FROM (" + keys + ") hits ORDER BY " + order
	if q.filters.VersionFirst {
		sql = q.with + ", hits AS MATERIALIZED (" + keys + ") SELECT h.id,h.repo_id,h.path" + searchVersionSource + " ORDER BY " + searchVersionOrder
	}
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
	matches, err := searchMatchesByID(ctx, tx, ids)
	return matches, total, err
}

func searchMatchesByID(ctx context.Context, tx readQueries, ids []domain.AssetID) ([]spi.AssetSearchMatch, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, "SELECT "+searchColumns+` FROM unnest($1::uuid[]) WITH ORDINALITY AS page(id,ordinal)
		JOIN assets a ON a.id=page.id JOIN repositories r ON r.id=a.repo_id LEFT `+coordinateJoin+` ORDER BY page.ordinal`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSearchMatch)
}
