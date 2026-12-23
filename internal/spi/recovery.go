package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type RecoveryStore interface {
	SetRecoveryDays(context.Context, domain.RepoID, time.Time, int) error
	HoldRetentionFiles(context.Context, domain.RetentionRunPlan, []domain.Asset, int) error
	PreviewRestore(context.Context, domain.RestoreRequest) (domain.RestoreSummary, error)
	LoadRecoveryBatch(context.Context, domain.RestoreRequest) (domain.RecoveryBatch, error)
	LockRecoveryBatch(context.Context, domain.RestoreRequest) (domain.RestoreSummary, error)
	CompleteRestore(context.Context, domain.RestoreRequest, int64) (time.Time, error)
	ReleaseExpiredRecovery(context.Context) error
}

// ManualDeletion is captured before the catalog mutation in the same publication.
// A directory target includes its trailing slash.
type ManualDeletion struct {
	NamedReferences bool
	RepoID          domain.RepoID
	ActorID         domain.UserID
	Target          string
	Days            int
	IDs             []domain.AssetID
}

type ManualRecoveryStore interface {
	ManualRecoveryDays(context.Context, domain.RepoID) (int, error)
	HoldManualDeletion(context.Context, ManualDeletion) error
}

// RecoveryMetadataPlanner rebuilds only indexes changed by the original
// retention run. The kernel fences those writes against the receipt.
type RecoveryMetadataPlanner interface {
	PlanRecoveryMetadata(files []domain.RecoveryFile, changed []domain.RecoveryMetadata, walk func(string, func(domain.Asset) error) error) ([]RetentionReplacement, error)
}

type RecoveryRootStore interface {
	RecoveryRoots(context.Context, domain.RepoID, string) ([]domain.Asset, error)
}
