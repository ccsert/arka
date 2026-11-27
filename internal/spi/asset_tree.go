package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type AssetTreeStore interface {
	BrowseRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool) (AssetTreePage, error)
}

type AssetTreeEntry struct {
	Key       string
	ItemCount int64
	Asset     domain.Asset // populated for files
}

type AssetTreePage struct {
	Entries      []AssetTreeEntry
	TotalEntries int64
	HasMore      bool
	NextCursor   string
}
