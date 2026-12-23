package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// SearchPrimaryAssets is implemented by formats with protocol-facing published
// assets distinct from internal storage objects.
type SearchPrimaryAssets interface {
	PrimaryAssetPathPrefix() string
}

// StoredFileFilter narrows a repository inventory before path authorization
// and pagination. Suffixes are case insensitive, filenames are exact.
type StoredFileFilter struct {
	Repository         domain.RepoID
	Contains, Filename string
	Suffixes, Paths    []string
}

type AssetSearchFilters struct {
	Files                           *StoredFileFilter `json:"files,omitempty"`
	ExcludeEvidence                 bool              `json:"excludeEvidence,omitempty"`
	VersionFirst                    bool              `json:"VersionFirst,omitempty"`
	PrimaryPathPrefixes             map[string]string `json:"PrimaryPathPrefixes,omitempty"`
	Query, Namespace, Name, Version string
	SHA256, SHA1, MD5               string
	Properties                      []domain.PropertyEntry `json:"Properties,omitempty"`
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

// SearchPathPrefixEquivalence is an optional format-driver capability. It
// reports whether, for paths admitted by a canonical literal selector, a
// grant prefix match on any derived coordinate implies a match on the path.
type SearchPathPrefixEquivalence interface {
	SearchPathPrefixEquivalent(grantPrefix, selectorPath string) bool
}

// AssetSearchPathRule is a necessary path condition. Authorization still
// verifies candidates using the original grant and format-aware scope.
type AssetSearchPathRule struct {
	Value     string
	Canonical bool // Match the selector's leading-slash path.
	DotStyle  bool // Match path separators after folding dots into slashes.
	Exact     bool
}

// AssetSearchGrantPath intersects a selector condition and a union of
// prefix alternatives. Multiple grants for a repository are alternatives.
type AssetSearchGrantPath struct {
	Selector *AssetSearchPathRule
	Prefixes []AssetSearchPathRule
}

// A repository with no path rules has no SQL path restriction.
type AssetSearchScope struct {
	Repository domain.RepoID
	Paths      []AssetSearchGrantPath
}

type ScopedAssetSearch struct {
	Presentations map[domain.RepoID]CatalogPresentation
	Scopes        []AssetSearchScope
	Filters       AssetSearchFilters
	Limit, Offset int
	Allow         func(domain.RepoID, string) bool
	Bounded       bool
	Cursor        string
	CursorScope   string
}

type ScopedAssetSearchPage struct {
	Items      []AssetSearchMatch
	Total      int64
	NextCursor string
}

type ScopedAssetSearchStore interface {
	SearchScopedAssetsPage(context.Context, ScopedAssetSearch) (ScopedAssetSearchPage, error)
}

type AssetReviewStore interface {
	ReviewDuplicateSpace(context.Context, domain.DuplicateSelection, int) (domain.DuplicateSpace, error)
	ReviewAssets(context.Context, domain.AssetReviewFilter) (domain.AssetReviewPage, error)
	ReviewSpace(context.Context, []domain.ReviewTarget) ([]domain.ReviewedObject, error)
}

type AssetImpactStore interface {
	AssetImpact(context.Context, domain.Asset, string) (domain.AssetImpact, error)
}
