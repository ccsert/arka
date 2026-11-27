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
}

type AssetSearchStore interface {
	// SearchAssets visits candidates in repository-name and asset-path order.
	// The visitor must not call back into the store while the query holds its connection.
	SearchAssets(ctx context.Context, repositories []domain.RepoID, filters AssetSearchFilters, visit func(AssetSearchMatch)) error
}
