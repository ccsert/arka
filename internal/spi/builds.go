package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type AssetPropertyStore interface {
	GetAssetByID(context.Context, domain.AssetID) (domain.Asset, error)
	ListAssetProperties(context.Context, domain.AssetID) ([]domain.PropertyEntry, error)
	SaveAssetProperties(context.Context, domain.AssetID, []domain.PropertyEntry, bool) ([]domain.PropertyEntry, error)
	DeleteAssetProperty(context.Context, domain.AssetID, string) error
}

type BuildStore interface {
	AssetPropertyStore
	// Lock repositories in ID order and join catalog writes under the given repository.
	WithBuildWrite(context.Context, []domain.RepoID, domain.RepoID, func(context.Context) error) error
	InsertBuild(context.Context, domain.Build) (domain.Build, error)
	GetBuild(context.Context, domain.BuildID, bool) (domain.Build, error)
	ListBuildsAfter(context.Context, domain.BuildFilter, domain.BuildPosition, int) ([]domain.Build, error)
	DeleteBuild(context.Context, domain.BuildID) error
	InsertBuildPromotion(context.Context, domain.BuildPromotion) (domain.BuildPromotion, error)
	EnqueueAsyncJob(context.Context, domain.AsyncJob) (domain.AsyncJob, error)
}

// PromotionDownloadGuard evaluates download policy without recording a download attempt.
type PromotionDownloadGuard interface {
	CheckPromotionDownload(context.Context, domain.Repository, domain.Asset) error
}
