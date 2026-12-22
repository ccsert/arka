package postgres

import (
	"container/heap"
	"context"
	"encoding/base64"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

// Ordered tree cursors carry the last row's sort values, so browsing can
// continue even if that row is removed between pages. The marker is distinct
// from valid tag names and fits the existing opaque f:/d: cursor contract.
const orderedTreeCursor = "f:@v1."

func encodeOrderedTreeCursor(e spi.AssetTreeEntry) string {
	return orderedTreeCursor + strconv.FormatInt(e.UpdatedAt.UnixMicro(), 10) + "." + base64.RawURLEncoding.EncodeToString([]byte(e.Key))
}

func decodeOrderedTreeCursor(cursor string) (spi.AssetTreeEntry, error) {
	raw, ok := strings.CutPrefix(cursor, orderedTreeCursor)
	if !ok {
		return spi.AssetTreeEntry{Key: cursor}, nil
	}
	ts, key, ok := strings.Cut(raw, ".")
	micros, err := strconv.ParseInt(ts, 10, 64)
	decoded, keyErr := base64.RawURLEncoding.DecodeString(key)
	if !ok || err != nil || keyErr != nil || len(decoded) < 3 ||
		!(strings.HasPrefix(string(decoded), "f:") || strings.HasPrefix(string(decoded), "d:")) ||
		strings.ContainsAny(string(decoded), "/\x00") {
		return spi.AssetTreeEntry{}, domain.InvalidInput("invalid version-ordered tree cursor")
	}
	return spi.AssetTreeEntry{Key: string(decoded), UpdatedAt: time.UnixMicro(micros)}, nil
}

type treeOrderHeap struct {
	items []spi.AssetTreeEntry
	order spi.AssetTreeOrder
}

func (h treeOrderHeap) Len() int           { return len(h.items) }
func (h treeOrderHeap) Less(i, j int) bool { return h.order(h.items[i], h.items[j]) > 0 }
func (h treeOrderHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *treeOrderHeap) Push(v any)        { h.items = append(h.items, v.(spi.AssetTreeEntry)) }
func (h *treeOrderHeap) Pop() any {
	i := len(h.items) - 1
	item := h.items[i]
	h.items = h.items[:i]
	return item
}

func orderedTreePage(ctx context.Context, tx pgx.Tx, repoID domain.RepoID, pattern, prefix string, limit int, cursor string, allowed func(string) bool, order spi.AssetTreeOrder) (spi.AssetTreePage, error) {
	after, err := decodeOrderedTreeCursor(cursor)
	if err != nil {
		return spi.AssetTreePage{}, err
	}
	rows, err := tx.Query(ctx, treeCandidates+`SELECT key,path,updated_at FROM children ORDER BY key,path COLLATE "C"`, repoID, pattern, prefix)
	if err != nil {
		return spi.AssetTreePage{}, err
	}
	defer rows.Close()
	top := treeOrderHeap{items: make([]spi.AssetTreeEntry, 0, limit+1), order: order}
	var page spi.AssetTreePage
	var group spi.AssetTreeEntry
	var first, last string
	flush := func() {
		if group.Key == "" {
			return
		}
		page.TotalEntries++
		if after.Key != "" && order(group, after) <= 0 {
			return
		}
		group.CompactName = compactTreeName(group.Key, strings.TrimPrefix(first, prefix), strings.TrimPrefix(last, prefix))
		// Only keep the best limit+1 entries; neither visibility filtering nor
		// sorting is applied after a lexically truncated page.
		if top.Len() <= limit {
			heap.Push(&top, group)
		} else if order(group, top.items[0]) < 0 {
			top.items[0] = group
			heap.Fix(&top, 0)
		}
	}
	for rows.Next() {
		var key, path string
		var updated time.Time
		if err := rows.Scan(&key, &path, &updated); err != nil {
			return spi.AssetTreePage{}, err
		}
		if allowed != nil && !allowed(path) {
			continue
		}
		if key != group.Key {
			flush()
			group = spi.AssetTreeEntry{Key: key, UpdatedAt: updated}
			first = path
		}
		last = path
		group.ItemCount++
	}
	if err := rows.Err(); err != nil {
		return spi.AssetTreePage{}, err
	}
	flush()
	slices.SortFunc(top.items, order)
	page.Entries = top.items
	return page, nil
}
