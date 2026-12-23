package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

const PreviewLifetime = 7 * 24 * time.Hour

type RetentionPreviewProgress struct {
	GuardedFiles    int64         `json:"guardedFiles,omitempty"`
	RepoID          domain.RepoID `json:"repoId"`
	DryRun          bool          `json:"dryRun"`
	Stage           string        `json:"stage"`
	Scanned         int64         `json:"scanned"`
	EvaluatedCount  int64         `json:"evaluatedCount"`
	DeletedAssets   int64         `json:"deletedAssets"`
	ReclaimedBytes  int64         `json:"reclaimedBytes"`
	CompanionCount  int64         `json:"companionCount"`
	PolicyUpdatedAt time.Time     `json:"policyUpdatedAt"`
	EvaluatedAt     time.Time     `json:"evaluatedAt"`
	Versions        []string      `json:"versions,omitempty"`
	DeletedPaths    []string      `json:"deletedPaths"`
	PathsTruncated  bool          `json:"pathsTruncated,omitempty"`
}

type RetentionPreviewItem struct {
	Candidate domain.RetentionCandidate
	SizeBytes int64
}

type RetentionProtectionStore interface {
	SetRetentionProtection(context.Context, domain.RepoID, time.Time, domain.RetentionProtection) error
}

type RetentionGuardStore interface {
	ProtectedRetentionPaths(context.Context, domain.RepoID, string) (map[string]string, error)
}

type RetentionPreviewStore interface {
	StreamRetentionAssets(context.Context, domain.RepoID, string, func(domain.Asset, string) error) error
	WritePreviewBatch(context.Context, domain.AsyncJobID, RetentionPreviewProgress, []RetentionPreviewItem, bool) error
	PreviewItems(context.Context, domain.AsyncJobID, int, int) ([]RetentionPreviewItem, int64, error)
}

type RetentionHoldStore interface {
	ChangeRetentionHolds(context.Context, domain.RetentionHoldChange) error
	ListRetentionHolds(context.Context, domain.RepoID, string, int, int) (domain.RetentionHoldPage, error)
}
