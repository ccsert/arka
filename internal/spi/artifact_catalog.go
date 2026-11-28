package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// CatalogCursor is an ordering key. Wire serialization belongs to the caller.
type CatalogCursor struct {
	Value, Repository, ID string
}

type CatalogQuery struct {
	AssetSearchFilters
	Repository, Format, Sort      string
	Descending, Components        bool
	After                         CatalogCursor
	RepoID                        domain.RepoID
	Selection                     AssetSelection
	PathExact, PathSuffix, SHA512 string
}

type CatalogAsset struct {
	AssetSearchMatch
	ArtifactID *domain.ArtifactID
	Cursor     CatalogCursor
}

type ArtifactCatalogStore interface {
	WalkArtifactCatalog(context.Context, []domain.RepoID, CatalogQuery, func(CatalogAsset) bool) error
}
