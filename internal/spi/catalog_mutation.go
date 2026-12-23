package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// AssetSelection addresses one exact asset, one coordinate, or a directory's descendants.
type AssetSelection struct {
	Directory  string
	Standalone bool
	AssetID    domain.AssetID
	ArtifactID domain.ArtifactID
}

type SelectedAsset struct {
	SHA256     string
	ID         domain.AssetID
	Path       string
	SizeBytes  int64
	Coordinate *Coordinate
}

type AssetMutationStore interface {
	WithAssetMutation(context.Context, domain.RepoID, func(context.Context) error) error
	WalkSelectedAssets(context.Context, domain.RepoID, AssetSelection, func(SelectedAsset)) error
	DeleteSelectedAssets(context.Context, domain.RepoID, AssetSelection) (int64, error)
}
