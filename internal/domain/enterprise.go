package domain

import (
	"database/sql/driver"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type WebhookID struct{ uuid.UUID }
type WebhookDeliveryID struct{ uuid.UUID }
type RetentionPolicyID struct{ uuid.UUID }
type OIDCProviderID struct{ uuid.UUID }

func NewWebhookID() WebhookID                 { return WebhookID{uuid.New()} }
func NewWebhookDeliveryID() WebhookDeliveryID { return WebhookDeliveryID{uuid.New()} }
func NewRetentionPolicyID() RetentionPolicyID { return RetentionPolicyID{uuid.New()} }
func NewOIDCProviderID() OIDCProviderID       { return OIDCProviderID{uuid.New()} }

func ParseWebhookID(s string) (WebhookID, error) {
	id, err := uuid.Parse(s)
	return WebhookID{id}, err
}
func ParseWebhookDeliveryID(s string) (WebhookDeliveryID, error) {
	id, err := uuid.Parse(s)
	return WebhookDeliveryID{id}, err
}
func ParseRetentionPolicyID(s string) (RetentionPolicyID, error) {
	id, err := uuid.Parse(s)
	return RetentionPolicyID{id}, err
}
func ParseOIDCProviderID(s string) (OIDCProviderID, error) {
	id, err := uuid.Parse(s)
	return OIDCProviderID{id}, err
}

func (id WebhookID) IsZero() bool         { return id.UUID == uuid.Nil }
func (id WebhookDeliveryID) IsZero() bool { return id.UUID == uuid.Nil }
func (id RetentionPolicyID) IsZero() bool { return id.UUID == uuid.Nil }
func (id OIDCProviderID) IsZero() bool    { return id.UUID == uuid.Nil }

func (id *WebhookID) Scan(src any) error                  { return scanUUID(&id.UUID, src) }
func (id WebhookID) Value() (driver.Value, error)         { return id.UUID.String(), nil }
func (id *WebhookDeliveryID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id WebhookDeliveryID) Value() (driver.Value, error) { return id.UUID.String(), nil }
func (id *RetentionPolicyID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id RetentionPolicyID) Value() (driver.Value, error) { return id.UUID.String(), nil }
func (id *OIDCProviderID) Scan(src any) error             { return scanUUID(&id.UUID, src) }
func (id OIDCProviderID) Value() (driver.Value, error)    { return id.UUID.String(), nil }

// WebhookUpdate changes only the supplied subscription and credential fields.
type WebhookUpdate struct {
	Name, URL, Secret         *string
	Events, Formats           *[]string
	RepositoryIDs             *[]RepoID
	Enabled                   *bool
	Headers                   *map[string]string
	ClearSecret, ClearHeaders bool
}

// Webhook subscribes to domain EventBus actions and optional repository and format scopes.
type Webhook struct {
	RepositoryIDs []RepoID
	Formats       []string
	Headers       map[string]string
	ID            WebhookID
	Name          string
	URL           string
	Secret        string // HMAC-SHA256 signing secret; never returned in API DTOs.
	Events        []string
	Enabled       bool
	TargetVersion int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// WebhookDelivery records a single delivery attempt for auditability and replay.
type WebhookDelivery struct {
	ID            WebhookDeliveryID
	WebhookID     WebhookID
	EventAction   string
	Payload       json.RawMessage
	StatusCode    int
	Success       bool
	ErrorMessage  string
	DurationMs    int64
	TargetVersion int64
	CreatedAt     time.Time
}

// RetentionPolicy governs automated asset cleanup on a repository.
type RetentionRule struct {
	PathPrefix   string
	IncludeRegex string
	MaxAgeDays   int
	IdleDays     int
	MinSizeBytes int64
}

type RetentionProtection struct {
	BuildProtection string
	ProtectedPrefix string
}

type RetentionPolicy struct {
	RetentionProtection
	RecoveryDays      int
	Schedule          *RetentionSchedule
	ScheduledJob      AsyncJobID
	Bindings          []RetentionDefinition
	ManualOnly        bool
	ExpectedUpdatedAt *time.Time
	Rules             []RetentionRule
	IncludeRegex      string
	ExcludeRegex      string
	MinSizeBytes      int64
	ID                RetentionPolicyID
	RepoID            RepoID
	Enabled           bool
	MaxAgeDays        int
	KeepLastVersions  int
	PathPrefix        string
	LastRunAt         *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// RetentionRunResult summarizes a dry-run or live retention sweep.
type RetentionRunResult struct {
	RecoveryMetadata  []RecoveryMetadata
	HoldsChecked      bool
	Inventory         *RetentionInventory
	ProtectionChecked bool
	GuardedFiles      int64
	Versions          []string
	RepositoryFiles   int64
	BlockedBy         string
	Limit             *RetentionSchedule
	PlanID            RetentionPlanID
	ExpiresAt         *time.Time
	CompanionCount    int64
	RepoID            RepoID
	DryRun            bool
	EvaluatedCount    int64
	DeletedAssets     int64
	ReclaimedBytes    int64
	DeletedPaths      []string
	Semantic          *RetentionSemanticSummary
	Candidates        []RetentionCandidate
}

type RetentionCandidate struct {
	Policies   []string
	Path       string
	RuleGroups []int
	Derived    bool
}

type RetentionGrouping string

const (
	RetentionByAsset          RetentionGrouping = "asset"
	RetentionBySnapshotBuild  RetentionGrouping = "maven_snapshot_build"
	RetentionByManifestDigest RetentionGrouping = "oci_manifest_digest"
)

type RetentionSemanticSummary struct {
	Grouping              RetentionGrouping
	RetainedGroups        int64
	DeletedGroups         int64
	ProtectedSharedLayers int64
}

// BlobGCResult summarizes an unreferenced physical blob garbage collection pass.
type BlobGCResult struct {
	DryRun         bool
	OrphanedBlobs  int64
	DeletedBlobs   int64
	ReclaimedBytes int64
}

// OIDCProvider configures an external OpenID Connect identity provider.
type OIDCProvider struct {
	ID           OIDCProviderID
	Name         string
	IssuerURL    string
	ClientID     string
	ClientSecret string // Never exposed in API DTOs.
	RedirectURL  string
	Scopes       []string
	DefaultRole  Role
	AdminGroups  []string
	Enabled      bool
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// RetentionRunPlan binds a preview to the exact snapshot and its derived changes.
type RetentionRunPlan struct {
	ID                     RetentionPlanID
	RepoID                 RepoID
	ActorID                UserID
	PolicyID               RetentionPolicyID
	PolicyUpdatedAt        time.Time
	Revision               int64
	Fingerprint            []byte
	EvaluatedAt, ExpiresAt time.Time
	Result                 *RetentionRunResult
}

type RetentionDefinition struct {
	Archived      bool
	StateRevision int64
	ID            RetentionDefinitionID
	Name          string
	Version       int
	PathPrefix    string
	ProtectOnly   bool
	KeepLatest    int
	MaxAgeDays    int
	CreatedAt     time.Time
	Repositories  []RepoID
}

type RetentionBindingChange struct {
	DefinitionID RetentionDefinitionID
	PreviousID   RetentionDefinitionID
	Detach       bool
	Repositories []RepoID
}
