package spi

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
	"time"
)

const PreviewLifetime = 7 * 24 * time.Hour

type RetentionPreviewProgress struct {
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

type RetentionPreviewStore interface {
	StreamRetentionAssets(context.Context, domain.RepoID, func(domain.Asset) error) error
	WritePreviewBatch(context.Context, domain.AsyncJobID, RetentionPreviewProgress, []RetentionPreviewItem, bool) error
	PreviewItems(context.Context, domain.AsyncJobID, int, int) ([]RetentionPreviewItem, int64, error)
}
