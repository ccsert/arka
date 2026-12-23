package domain

import (
	"database/sql/driver"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// AsyncJobID uniquely identifies a durable asynchronous background job.
type AsyncJobID struct{ uuid.UUID }

func NewAsyncJobID() AsyncJobID { return AsyncJobID{uuid.New()} }

func ParseAsyncJobID(s string) (AsyncJobID, error) {
	id, err := uuid.Parse(s)
	return AsyncJobID{id}, err
}

func (id AsyncJobID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *AsyncJobID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id AsyncJobID) Value() (driver.Value, error) { return id.UUID.String(), nil }

// AsyncJobKind enumerates durable background job types coordinated across replicas.
type AsyncJobKind string

const (
	JobKindBlobGC            AsyncJobKind = "blob_gc"
	JobKindRetentionImpact   AsyncJobKind = "retention_impact"
	JobKindRetentionRun      AsyncJobKind = "retention_run"
	JobKindMetadataReindex   AsyncJobKind = "metadata_reindex"
	JobKindWebhookDelivery   AsyncJobKind = "webhook_delivery"
	JobKindMigrationSync     AsyncJobKind = "migration_sync"
	JobKindVulnerabilityScan AsyncJobKind = "vulnerability_scan"
)

func (k AsyncJobKind) Valid() bool {
	switch k {
	case JobKindRetentionImpact, JobKindBlobGC, JobKindRetentionRun, JobKindMetadataReindex, JobKindWebhookDelivery, JobKindMigrationSync, JobKindVulnerabilityScan:
		return true
	default:
		return false
	}
}

// AsyncJobStatus represents the durable lifecycle state of an AsyncJob.
type AsyncJobStatus string

const (
	JobStatusQueued     AsyncJobStatus = "queued"
	JobStatusRunning    AsyncJobStatus = "running"
	JobStatusSucceeded  AsyncJobStatus = "succeeded"
	JobStatusFailed     AsyncJobStatus = "failed"
	JobStatusDeadLetter AsyncJobStatus = "dead_letter"
	JobStatusCanceled   AsyncJobStatus = "canceled"
)

func (s AsyncJobStatus) Valid() bool {
	switch s {
	case JobStatusQueued, JobStatusRunning, JobStatusSucceeded, JobStatusFailed, JobStatusDeadLetter, JobStatusCanceled:
		return true
	default:
		return false
	}
}

// AsyncJob is a durable background unit of work claimed via PostgreSQL FOR UPDATE SKIP LOCKED.
type AsyncJob struct {
	AcknowledgedAt        *time.Time
	AcknowledgedBy        string
	AcknowledgementReason string
	ID                    AsyncJobID
	Kind                  AsyncJobKind
	Status                AsyncJobStatus
	Payload               json.RawMessage
	Result                json.RawMessage
	Attempts              int
	MaxAttempts           int
	RunAfter              time.Time
	LockedBy              string
	LockedAt              *time.Time
	LeaseUntil            *time.Time
	LastError             string
	CreatedBy             string
	RepoID                *RepoID
	StartedAt             *time.Time
	CompletedAt           *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// AsyncJobFilter filters queries over the async_jobs table.
type AsyncJobFilter struct {
	Attention string
	Kind      AsyncJobKind
	Status    AsyncJobStatus
	RepoID    *RepoID
	Limit     int
	Offset    int
}

type AsyncJobSummary struct {
	Running              int64
	Queued               int64
	Succeeded            int64
	OpenFailures         int64
	AcknowledgedFailures int64
}

// StoragePoolUsage aggregates repository count and deduplicated physical blob consumption per pool.
type StoragePoolUsage struct {
	PoolID          PoolID
	RepositoryCount int64
	BlobCount       int64
	TotalBytes      int64
}

// StoragePoolTestResult captures a live connectivity test against a storage pool.
type StoragePoolTestResult struct {
	OK        bool
	Driver    string
	LatencyMs int64
	Message   string
}

// ReadinessCheck describes one subsystem readiness check (PostgreSQL, default BlobStore, etc.).
type ReadinessCheck struct {
	Name      string
	Status    string
	LatencyMs int64
	Message   string
}

// ReadinessStatus aggregates live readiness across critical dependencies for K8s probes.
type ReadinessStatus struct {
	Status    string
	ReplicaID string
	Checks    []ReadinessCheck
}

type PoolRepositoryUsage struct {
	ID                                RepoID
	Name                              string
	AssetCount, UsedBytes, QuotaBytes int64
	QuotaWarnPercent                  int
}
type PoolUsageDay struct {
	Day                                                                                      string
	SampledAt                                                                                *time.Time
	RegisteredBytes, LogicalBytes                                                            int64
	RemovedFiles, RemovedBytes, RestoredFiles, RestoredBytes, CollectedBlobs, CollectedBytes int64
}
type PoolUsageDetail struct {
	LogicalBytes, ActiveBytes, ActiveBlobs, HeldBytes, HeldBlobs, PendingBytes, PendingBlobs, RetryBlobs int64
	History                                                                                              []PoolUsageDay
	PoolID                                                                                               PoolID
	MeasuredAt                                                                                           time.Time
	BlobCount, PhysicalBytes, ReclaimableBlobCount, ReclaimableBytes                                     int64
	Repositories                                                                                         []PoolRepositoryUsage
}

type RepositoryQuotaTarget struct {
	RepoID            RepoID
	ExpectedUpdatedAt time.Time
}
type RepositoryQuotas struct {
	Targets     []RepositoryQuotaTarget
	Bytes       int64
	WarnPercent int
}

type GrantReview struct {
	ActiveAccounts, ChangedAccounts, RemainingAccounts int
	ImpactRevision                                     string
	RepoID                                             RepoID
	GrantID                                            GrantID
	Before                                             Permission
	RepoName, Format                                   string
}

type GrantBatch struct {
	SelectorID *SelectorID
	UserID     *UserID
	TeamID     *TeamID
	PathPrefix string
	Permission Permission // Empty means remove the direct grant.
	Targets    []GrantReview
}

type AssetReviewFilter struct {
	IncludeRevision     bool
	View, Query, SHA256 string
	RepoID              *RepoID
	Days, Limit, Offset int
	MinBytes            int64
}

type AssetReview struct {
	RepoID                      RepoID
	RepoName, Path, SHA256      string
	SizeBytes, Copies           int64
	UpdatedAt                   time.Time
	LastDownloadedAt, HeldUntil *time.Time
	Held                        bool
	HoldRevision                int64
}

type AssetReviewPage struct {
	Items    []AssetReview
	Total    int64
	Revision string
}

type ReviewTarget struct {
	RepoID       RepoID
	Path, SHA256 string
	HoldRevision int64
}

type ReviewedObject struct {
	PoolID                                    PoolID
	PoolName, SHA256, State                   string
	Selected, References, Bytes, LogicalBytes int64
}

type DuplicateSelection struct {
	RepoID                  *RepoID
	Query, SHA256, Revision string
	Total                   int64
}

type ReviewedRepository struct {
	RepoID           RepoID
	Name, Revision   string
	Paths, Permanent int64
	LatestExpiry     *time.Time
}

type DuplicateSpace struct {
	Groups                                        []ReviewedRepository
	Objects                                       []ReviewedObject
	Total                                         int
	LogicalBytes, RegisteredBytes, ExclusiveBytes int64
}
