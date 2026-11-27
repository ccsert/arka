package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type AssetSearchFilters struct {
	Query, Namespace, Name, Version string
	SHA256, SHA1, MD5               string
}

type AssetSearchMatch struct {
	Asset                    domain.Asset
	Namespace, Name, Version string
	Repository               AssetSearchRepository
}

// AssetSearchRepository identifies the origin and protocol of a search hit.
type AssetSearchRepository struct {
	ID           domain.RepoID
	Name, Format string
	Type         domain.RepoType
}

type CatalogSearchPage struct {
	Items            []AssetSearchMatch
	Total            int64
	RequiresPathAuth bool
}

// Full-repository searches can resolve policy and data in a single snapshot.
// RequiresPathAuth delegates mixed or path-only grants to the format-aware kernel.
type CatalogSearchStore interface {
	SearchCatalogPage(context.Context, domain.Principal, string, string, AssetSearchFilters, int, int) (CatalogSearchPage, error)
}

type AssetSearchStore interface {
	// SearchAssets visits candidates in repository-name and asset-path order.
	// The visitor must not call back into the store while the query holds its connection.
	SearchAssets(ctx context.Context, repositories []domain.RepoID, filters AssetSearchFilters, visit func(AssetSearchMatch)) error
}
