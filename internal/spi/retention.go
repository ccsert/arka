package spi

import (
	"context"
	"io"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// SemanticRetentionPlanner plans against a complete repository snapshot so scope
// and exclusion filters cannot hide members or references from the format.
type SemanticRetentionPlanner interface {
	RetentionGrouping() domain.RetentionGrouping
	PlanRetention(context.Context, RetentionInput) (RetentionPlan, error)
}

type RetentionInput struct {
	Repository       domain.Repository
	Assets           []domain.Asset
	KeepLastVersions int
	Now              time.Time
	Eligible         func(domain.Asset) bool
	Open             func(context.Context, domain.Asset) (io.ReadCloser, error)
}

type RetentionReplacement struct {
	Path        string
	ContentType string
	Data        []byte
}

type RetentionPlan struct {
	Unmanaged    []domain.Asset
	Delete       []domain.Asset
	Replacements []RetentionReplacement
	Summary      domain.RetentionSemanticSummary
}

func RetentionGrouping(registry *FormatRegistry, repo domain.Repository) domain.RetentionGrouping {
	if registry != nil {
		driver, _ := registry.Get(repo.Format)
		if planner, ok := driver.(SemanticRetentionPlanner); ok {
			return planner.RetentionGrouping()
		}
	}
	return domain.RetentionByAsset
}

type RetentionPlanStore interface {
	SaveRetentionPlan(context.Context, domain.RetentionRunPlan) error
	LoadRetentionPlan(context.Context, domain.RetentionPlanID, domain.RepoID, domain.UserID) (domain.RetentionRunPlan, error)
	CompleteRetentionPlan(context.Context, domain.RetentionRunPlan, domain.RetentionRunResult) error
}
