package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type AssetTreeStore interface {
	TreeCoordinates(ctx context.Context, repoID domain.RepoID, ids []domain.ArtifactID) (map[domain.ArtifactID]domain.Artifact, error)
	BrowseRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool) (AssetTreePage, error)
}

// AssetTreeOrderProvider optionally selects version ordering for a format-owned
// directory. The generic tree keeps its existing lexical order elsewhere.
type AssetTreeOrderProvider interface {
	TreeEntryOrder(prefix string) AssetTreeOrder
}

type AssetTreeOrder func(a, b AssetTreeEntry) int

type OrderedAssetTreeStore interface {
	BrowseOrderedRepositoryTree(ctx context.Context, repoID domain.RepoID, prefix string, limit int, cursor string, allowedPath func(string) bool, order AssetTreeOrder, focus string) (AssetTreePage, error)
}

type AssetTreeEntry struct {
	Source       string // first visible local source for a group file
	OtherSources int
	UpdatedAt    time.Time // latest permitted descendant or file timestamp
	Version      string    // authoritative coordinate when this entry represents a version
	Key          string
	ItemCount    int64
	CompactName  string       // common directory chain relative to the requested prefix
	Asset        domain.Asset // populated for files
}

type AssetTreePage struct {
	Entries      []AssetTreeEntry
	Focused      *AssetTreeEntry
	TotalEntries int64
	HasMore      bool
	NextCursor   string
}

// GroupFileProvider opts in only paths with direct file resolution through a
// group. Generated indexes and synthesized responses are not stored files.
type GroupFileProvider interface {
	GroupFile(path string) bool
}

// GroupTreeStore streams each stored file once per leaf ordered by child key
// and complete path (bytewise). No blob locations or uploader data are needed.
type GroupTreeStore interface {
	WalkGroupFiles(ctx context.Context, ids []domain.RepoID, prefix string, visit func(key string, file domain.Asset) error) error
}
