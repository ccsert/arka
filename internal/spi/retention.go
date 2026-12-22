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
	// Protected includes direct guards and their complete format units.
	Protected func(string) bool
	// NewKeepCheck creates independent counters for each image or snapshot coordinate.
	// Call in newest-first order, once per complete version.
	NewKeepCheck     func() func([]domain.Asset) bool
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

type RetentionOperations interface {
	SetRetentionSchedule(context.Context, domain.RetentionScheduleChange) error
	RetentionHistory(context.Context, domain.RepoID, int, int) ([]domain.RetentionHistoryEntry, int64, error)
	RetentionHistoryItems(context.Context, domain.RepoID, domain.RetentionPlanID, int, int) ([]domain.RetentionCandidate, int64, error)
}

type RetentionLibrary interface {
	ListRetentionDefinitions(context.Context) ([]domain.RetentionDefinition, error)
	PublishRetentionDefinition(context.Context, domain.RetentionDefinition) (domain.RetentionDefinition, error)
	ChangeRetentionBindings(context.Context, domain.RetentionBindingChange) error
}

// RetentionGuardProvider opts semantic planners into repository protection.
// Keys are stored paths; values identify the protected file anchoring a unit.
type RetentionGuardProvider interface {
	RetentionGuards(assets []domain.Asset, protected func(string) bool) map[string]string
}
