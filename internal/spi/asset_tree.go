package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type AssetTreeStore interface {
	BrowseRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool) (AssetTreePage, error)
}

// AssetTreeOrderProvider optionally selects version ordering for a format-owned
// directory. The generic tree keeps its existing lexical order elsewhere.
type AssetTreeOrderProvider interface {
	TreeEntryOrder(prefix string) AssetTreeOrder
}

type AssetTreeOrder func(a, b AssetTreeEntry) int

type OrderedAssetTreeStore interface {
	BrowseOrderedRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool, order AssetTreeOrder) (AssetTreePage, error)
}

type AssetTreeEntry struct {
	UpdatedAt   time.Time // ordering metadata for a file; never needed for a directory
	Key         string
	ItemCount   int64
	CompactName string       // common directory chain relative to the requested prefix
	Asset       domain.Asset // populated for files
}

type AssetTreePage struct {
	Entries      []AssetTreeEntry
	TotalEntries int64
	HasMore      bool
	NextCursor   string
}
