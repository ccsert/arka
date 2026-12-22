package postgres

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var treeLikeEscape = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// PostgreSQL's C collation orders entry keys the same way as Go string comparisons.
const treeCandidates = `
WITH candidates AS (
	SELECT path, updated_at, artifact_id, substring(path FROM char_length($3::text) + 1) AS remainder
	FROM assets WHERE repo_id = $1 AND path LIKE $2
), children AS (
	SELECT path, updated_at, artifact_id, (CASE WHEN strpos(remainder, '/') > 0
		THEN 'd:' || split_part(remainder, '/', 1)
		ELSE 'f:' || remainder END) COLLATE "C" AS key
	FROM candidates WHERE remainder <> '' AND left(remainder, 1) <> '/'
)
`

func (s *Store) BrowseRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool) (spi.AssetTreePage, error) {
	return s.browseRepositoryTree(ctx, repoID, prefix, limit, cursor, allowedPath, nil, "")
}

func (s *Store) BrowseOrderedRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool, order spi.AssetTreeOrder, focus string) (spi.AssetTreePage, error) {
	return s.browseRepositoryTree(ctx, repoID, prefix, limit, cursor, allowedPath, order, focus)
}

func (s *Store) browseRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool, order spi.AssetTreeOrder, focus string) (spi.AssetTreePage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return spi.AssetTreePage{}, domain.Internal("begin asset tree read", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	pattern := treeLikeEscape.Replace(prefix) + "%"
	var page spi.AssetTreePage
	if order != nil {
		page, err = orderedTreePage(ctx, tx, repoID, pattern, prefix, limit, cursor, allowedPath, order, focus)
	} else if allowedPath == nil {
		page, err = treePage(ctx, tx, repoID, pattern, prefix, limit, cursor)
	} else {
		page, err = scopedTreePage(ctx, tx, repoID, pattern, prefix, limit, cursor, allowedPath)
	}
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeInvalidInput) {
			return spi.AssetTreePage{}, err
		}
		return spi.AssetTreePage{}, domain.Internal("list asset tree", err)
	}
	if len(page.Entries) > limit {
		page.Entries = page.Entries[:limit]
		page.HasMore = true
		page.NextCursor = page.Entries[limit-1].Key
		if order != nil {
			page.NextCursor = encodeOrderedTreeCursor(page.Entries[limit-1])
		}
	}
	if err := loadTreeFiles(ctx, tx, repoID, prefix, page.Entries); err != nil {
		return spi.AssetTreePage{}, domain.Internal("load asset tree files", err)
	}
	if page.Focused != nil {
		for _, e := range page.Entries {
			if e.Key == page.Focused.Key {
				page.Focused = nil
				break
			}
		}
		if page.Focused != nil {
			entries := []spi.AssetTreeEntry{*page.Focused}
			if err := loadTreeFiles(ctx, tx, repoID, prefix, entries); err != nil {
				return spi.AssetTreePage{}, domain.Internal("load focused tree file", err)
			}
			page.Focused = &entries[0]
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return spi.AssetTreePage{}, domain.Internal("commit asset tree read", err)
	}
	return page, nil
}

func treePage(ctx context.Context, tx pgx.Tx, repoID domain.RepoID, pattern, prefix string, limit int, cursor string) (spi.AssetTreePage, error) {
	rows, err := tx.Query(ctx, treeCandidates+`,
		grouped AS (SELECT key, count(*) AS item_count, min(path COLLATE "C") AS first_path, max(path COLLATE "C") AS last_path FROM children GROUP BY key),
		totals AS (SELECT count(*) AS total FROM grouped),
		page AS (SELECT key, item_count, first_path, last_path FROM grouped WHERE key > $4 ORDER BY key LIMIT $5)
		SELECT coalesce(page.key, ''), coalesce(page.item_count, 0), totals.total, coalesce(page.first_path, ''), coalesce(page.last_path, '')
		FROM totals LEFT JOIN page ON true ORDER BY page.key
	`, repoID, pattern, prefix, cursor, limit+1)
	if err != nil {
		return spi.AssetTreePage{}, err
	}
	defer rows.Close()

	var page spi.AssetTreePage
	for rows.Next() {
		var entry spi.AssetTreeEntry
		var first, last string
		if err := rows.Scan(&entry.Key, &entry.ItemCount, &page.TotalEntries, &first, &last); err != nil {
			return spi.AssetTreePage{}, err
		}
		if entry.Key != "" {
			entry.CompactName = compactTreeName(entry.Key, strings.TrimPrefix(first, prefix), strings.TrimPrefix(last, prefix))
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, rows.Err()
}

func scopedTreePage(ctx context.Context, tx pgx.Tx, repoID domain.RepoID, pattern, prefix string, limit int, cursor string, allowedPath func(string) bool) (spi.AssetTreePage, error) {
	rows, err := tx.Query(ctx, treeCandidates+`SELECT key, path FROM children ORDER BY key, path COLLATE "C"`, repoID, pattern, prefix)
	if err != nil {
		return spi.AssetTreePage{}, err
	}
	defer rows.Close()

	var page spi.AssetTreePage
	var previous, first string
	for rows.Next() {
		var key, path string
		if err := rows.Scan(&key, &path); err != nil {
			return spi.AssetTreePage{}, err
		}
		if !allowedPath(path) {
			continue
		}
		if key != previous {
			page.TotalEntries++
			previous, first = key, path
			if key > cursor && len(page.Entries) <= limit {
				page.Entries = append(page.Entries, spi.AssetTreeEntry{Key: key})
			}
		}
		if n := len(page.Entries); n > 0 && page.Entries[n-1].Key == key {
			page.Entries[n-1].ItemCount++
			page.Entries[n-1].CompactName = compactTreeName(key, strings.TrimPrefix(first, prefix), strings.TrimPrefix(path, prefix))
		}
	}
	return page, rows.Err()
}

// The common prefix of the lexical endpoints is shared by every visible descendant.
func compactTreeName(key, first, last string) string {
	name, directory := strings.CutPrefix(key, "d:")
	if !directory {
		return ""
	}
	end := 0
	for i := 0; i < min(len(first), len(last)) && first[i] == last[i]; i++ {
		if first[i] == '/' {
			end = i
		}
	}
	if end <= len(name) {
		return ""
	}
	return first[:end]
}

func loadTreeFiles(ctx context.Context, tx pgx.Tx, repoID domain.RepoID, prefix string, entries []spi.AssetTreeEntry) error {
	var paths []string
	fileEntries := make(map[string]*spi.AssetTreeEntry)
	for i := range entries {
		if name, ok := strings.CutPrefix(entries[i].Key, "f:"); ok {
			path := prefix + name
			paths = append(paths, path)
			fileEntries[path] = &entries[i]
		}
	}
	if len(paths) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `SELECT `+assetColumns+` FROM assets WHERE repo_id = $1 AND path = ANY($2)`, repoID, paths)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		asset, err := scanAsset(rows)
		if err != nil {
			return err
		}
		fileEntries[asset.Path].Asset = asset
	}
	return rows.Err()
}

// TreeCoordinates reads only the route fields of an already-authorized file page.
func (s *Store) TreeCoordinates(ctx context.Context, repoID domain.RepoID, ids []domain.ArtifactID) (map[domain.ArtifactID]domain.Artifact, error) {
	keys := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		keys[i] = id.UUID
	}
	rows, err := s.readQueries(ctx).Query(ctx, `SELECT id,namespace,name,version FROM artifacts WHERE repo_id=$1 AND id=ANY($2::uuid[])`, repoID, keys)
	if err != nil {
		return nil, domain.Internal("load tree coordinates", err)
	}
	defer rows.Close()
	out := make(map[domain.ArtifactID]domain.Artifact, len(ids))
	for rows.Next() {
		a := domain.Artifact{RepoID: repoID}
		if err := rows.Scan(&a.ID, &a.Namespace, &a.Name, &a.Version); err != nil {
			return nil, domain.Internal("read tree coordinate", err)
		}
		out[a.ID] = a
	}
	return out, rows.Err()
}
