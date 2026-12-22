package spi

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"time"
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
