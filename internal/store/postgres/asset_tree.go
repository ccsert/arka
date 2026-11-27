package postgres

import (
	"context"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var treeLikeEscape = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// PostgreSQL's C collation orders entry keys the same way as Go string comparisons.
const treeCandidates = `
WITH candidates AS (
	SELECT path, substring(path FROM char_length($3::text) + 1) AS remainder
	FROM assets WHERE repo_id = $1 AND path LIKE $2
), children AS (
	SELECT path, (CASE WHEN strpos(remainder, '/') > 0
		THEN 'd:' || split_part(remainder, '/', 1)
		ELSE 'f:' || remainder END) COLLATE "C" AS key
	FROM candidates WHERE remainder <> '' AND left(remainder, 1) <> '/'
)
`

func (s *Store) BrowseRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool) (spi.AssetTreePage, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return spi.AssetTreePage{}, domain.Internal("begin asset tree read", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	pattern := treeLikeEscape.Replace(prefix) + "%"
	var page spi.AssetTreePage
	if allowedPath == nil {
		page, err = treePage(ctx, tx, repoID, pattern, prefix, limit, cursor)
	} else {
		page, err = scopedTreePage(ctx, tx, repoID, pattern, prefix, limit, cursor, allowedPath)
	}
	if err != nil {
		return spi.AssetTreePage{}, domain.Internal("list asset tree", err)
	}
	if len(page.Entries) > limit {
		page.Entries = page.Entries[:limit]
		page.HasMore = true
		page.NextCursor = page.Entries[limit-1].Key
	}
	if err := loadTreeFiles(ctx, tx, repoID, prefix, page.Entries); err != nil {
		return spi.AssetTreePage{}, domain.Internal("load asset tree files", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return spi.AssetTreePage{}, domain.Internal("commit asset tree read", err)
	}
	return page, nil
}

func treePage(ctx context.Context, tx pgx.Tx, repoID domain.RepoID, pattern, prefix string, limit int, cursor string) (spi.AssetTreePage, error) {
	rows, err := tx.Query(ctx, treeCandidates+`,
		grouped AS (SELECT key, count(*) AS item_count FROM children GROUP BY key),
		totals AS (SELECT count(*) AS total FROM grouped),
		page AS (SELECT key, item_count FROM grouped WHERE key > $4 ORDER BY key LIMIT $5)
		SELECT coalesce(page.key, ''), coalesce(page.item_count, 0), totals.total
		FROM totals LEFT JOIN page ON true ORDER BY page.key
	`, repoID, pattern, prefix, cursor, limit+1)
	if err != nil {
		return spi.AssetTreePage{}, err
	}
	defer rows.Close()

	var page spi.AssetTreePage
	for rows.Next() {
		var entry spi.AssetTreeEntry
		if err := rows.Scan(&entry.Key, &entry.ItemCount, &page.TotalEntries); err != nil {
			return spi.AssetTreePage{}, err
		}
		if entry.Key != "" {
			page.Entries = append(page.Entries, entry)
		}
	}
	return page, rows.Err()
}

func scopedTreePage(ctx context.Context, tx pgx.Tx, repoID domain.RepoID, pattern, prefix string, limit int, cursor string, allowedPath func(string) bool) (spi.AssetTreePage, error) {
	rows, err := tx.Query(ctx, treeCandidates+`SELECT key, path FROM children ORDER BY key`, repoID, pattern, prefix)
	if err != nil {
		return spi.AssetTreePage{}, err
	}
	defer rows.Close()

	var page spi.AssetTreePage
	var previous string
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
			previous = key
			if key > cursor && len(page.Entries) <= limit {
				page.Entries = append(page.Entries, spi.AssetTreeEntry{Key: key})
			}
		}
		if n := len(page.Entries); n > 0 && page.Entries[n-1].Key == key {
			page.Entries[n-1].ItemCount++
		}
	}
	return page, rows.Err()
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
