package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type MigrationItemKind string
type MigrationItemStatus string

const (
	MigrationAsset      MigrationItemKind = "asset"
	MigrationUser       MigrationItemKind = "user"
	MigrationRole       MigrationItemKind = "role"
	MigrationPrivilege  MigrationItemKind = "privilege"
	MigrationSelector   MigrationItemKind = "content_selector"
	MigrationRouting    MigrationItemKind = "routing_rule"
	MigrationRepository MigrationItemKind = "repository_config"

	MigrationSucceeded MigrationItemStatus = "succeeded"
	MigrationFailed    MigrationItemStatus = "failed"
	MigrationManual    MigrationItemStatus = "manual_required"
	MigrationBlocked   MigrationItemStatus = "blocked"
	MigrationSkipped   MigrationItemStatus = "skipped"
)

func (k MigrationItemKind) Valid() bool {
	switch k {
	case MigrationAsset, MigrationUser, MigrationRole, MigrationPrivilege, MigrationSelector, MigrationRouting, MigrationRepository:
		return true
	default:
		return false
	}
}
func (s MigrationItemStatus) Valid() bool {
	switch s {
	case MigrationSucceeded, MigrationFailed, MigrationManual, MigrationBlocked, MigrationSkipped:
		return true
	default:
		return false
	}
}

// Item keys are source entity identifiers (asset keys are normalized inventory
// paths). They are scoped by job and kind and are never interpreted as URLs.
type MigrationItem struct {
	Kind                    MigrationItemKind
	Key, Reason, Expression string
	Status                  MigrationItemStatus
	RetryCount              int
	LastAttemptAt           time.Time
	SourceModifiedAt        *time.Time
	Attempted               bool
}

type MigrationItemFilter struct {
	Kind          MigrationItemKind
	Status        MigrationItemStatus
	Repository    string
	Keys          []string
	Limit, Offset int
}

type MigrationItemCount struct {
	Kind   MigrationItemKind
	Status MigrationItemStatus
	Count  int64
}

type MigrationCutoverState struct {
	Job                   domain.MigrationJob
	Mode                  string
	ScheduledAt           time.Time
	Watermark, VerifiedAt *time.Time
	GovernanceEvidence    *string
	WritePolicy           domain.WritePolicy
	Retry                 MigrationItemFilter
	Revision              int64
	Drifted               bool
	TargetName            string
	Items                 []MigrationItem
	Counts                []MigrationItemCount
	Total                 int64
}

type MigrationCutoverOptions struct {
	Mode   string
	Since  *time.Time
	Filter MigrationItemFilter
}

type cutoverRevisionKey struct{}

func WithCutoverRevision(ctx context.Context, revision int64) context.Context {
	return context.WithValue(ctx, cutoverRevisionKey{}, revision)
}

func CutoverRevision(ctx context.Context) int64 {
	revision, _ := ctx.Value(cutoverRevisionKey{}).(int64)
	return revision
}

type MigrationCutoverUser struct {
	Key, DisplayName, Email string
	Disabled                bool
	// RequireExistingAdministrator recognizes a preexisting local administrator
	// without creating, changing, or granting permissions to any user.
	RequireExistingAdministrator bool
}
type MigrationCutoverGrant struct {
	Permission domain.Permission
	Selector   string
}
type MigrationCutoverTeam struct {
	Key     string
	Members []string
	Grants  []MigrationCutoverGrant
}

type MigrationCutoverPlan struct {
	Items            []MigrationItem
	Users            []MigrationCutoverUser
	Teams            []MigrationCutoverTeam
	Selectors        []domain.ContentSelector
	Routing          *domain.RoutingRule
	WritePolicy      domain.WritePolicy
	RepositoryValid  bool
	SecurityReadable bool
}

// MigrationCutoverDriver describes source-specific equivalence, leaving all
// mutations to the migration runtime and PostgreSQL transaction.
type MigrationCutoverDriver interface {
	PlanCutover(context.Context, domain.MigrationSource, string, domain.Repository) (MigrationCutoverPlan, error)
}

type MigrationCutoverStore interface {
	QueueMigrationCutover(context.Context, domain.MigrationJob, *domain.AsyncJob, MigrationCutoverOptions) (domain.MigrationJob, error)
	MigrationCutover(context.Context, domain.MigrationJobID) (MigrationCutoverState, error)
	MigrationCutoverReport(context.Context, domain.MigrationJobID, MigrationItemFilter) (MigrationCutoverState, error)
	MigrationCutoverReadiness(context.Context, domain.MigrationJobID, bool, MigrationItemFilter) ([]MigrationCutoverState, error)
	ApplyMigrationGovernance(context.Context, MigrationCutoverState, MigrationCutoverPlan) error
	ApplyMigrationWritePolicy(context.Context, MigrationCutoverState, domain.WritePolicy, string) (string, error)
	RecordMigrationItems(context.Context, MigrationCutoverState, []MigrationItem, bool) error
	MarkMissingMigrationAssets(context.Context, MigrationCutoverState) error
	FinishMigrationCutover(context.Context, MigrationCutoverState, bool, *string) error
	MigrationTargetEvidence(context.Context, domain.RepoID, bool) (string, error)
	FailedMigrationKeys(context.Context, domain.MigrationJobID, MigrationItemFilter) ([]string, error)
}
