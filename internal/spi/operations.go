package spi

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

// AsyncJobStore persists and coordinates durable multi-replica background jobs in PostgreSQL.
type AsyncJobStore interface {
	EnqueueAsyncJob(ctx context.Context, job domain.AsyncJob) (domain.AsyncJob, error)
	GetAsyncJob(ctx context.Context, id domain.AsyncJobID) (domain.AsyncJob, error)
	ListAsyncJobs(ctx context.Context, filter domain.AsyncJobFilter) ([]domain.AsyncJob, int64, error)
	// ClaimNextAsyncJob atomically claims the next eligible queued or expired-lease job using
	// PostgreSQL SELECT ... FOR UPDATE SKIP LOCKED. Returns (zero, false, nil) when idle.
	ClaimNextAsyncJob(ctx context.Context, workerID string, leaseDuration time.Duration) (domain.AsyncJob, bool, error)
	ExtendAsyncJobLease(ctx context.Context, id domain.AsyncJobID, workerID string, leaseDuration time.Duration) error
	CompleteAsyncJob(ctx context.Context, id domain.AsyncJobID, result json.RawMessage) error
	// FailAsyncJob schedules a retry with backoff (status='queued', run_after=nextRunAt)
	// or moves the job to 'dead_letter' when deadLetter is true.
	FailAsyncJob(ctx context.Context, id domain.AsyncJobID, errMsg string, nextRunAt time.Time, deadLetter bool) error
	RetryAsyncJob(ctx context.Context, id domain.AsyncJobID) (domain.AsyncJob, error)
	CancelAsyncJob(ctx context.Context, id domain.AsyncJobID) (domain.AsyncJob, error)
}

// LeaseStore coordinates periodic cluster-wide tasks across stateless replicas.
type LeaseStore interface {
	// TryAcquireLease atomically acquires or renews a named lease if unheld or expired.
	TryAcquireLease(ctx context.Context, key string, holderID string, ttl time.Duration) (bool, error)
	// TryWithAdvisoryLock executes fn while holding a PostgreSQL session advisory lock.
	// Returns (false, nil) if another replica currently holds the lock.
	TryWithAdvisoryLock(ctx context.Context, lockKey string, fn func(context.Context) error) (bool, error)
}

// OperationsStore combines durable async jobs and distributed leases (implemented by postgres.Store).
type OperationsStore interface {
	JobSummary(ctx context.Context) (domain.AsyncJobSummary, error)
	SetJobAcknowledgement(ctx context.Context, id domain.AsyncJobID, actor, reason string, acknowledged bool, expectedUpdatedAt time.Time) (domain.AsyncJob, error)
	AsyncJobStore
	LeaseStore
}

// AsyncJobEnqueuer is the narrow enqueue surface injected into services (e.g. webhooks, migrations).
type AsyncJobEnqueuer interface {
	EnqueueAsyncJob(ctx context.Context, job domain.AsyncJob) (domain.AsyncJob, error)
}

// ReindexResult summarizes a format-specific metadata re-indexing pass.
type ReindexResult struct {
	ArtifactsIndexed int64  `json:"artifactsIndexed"`
	MetadataUpdated  int64  `json:"metadataUpdated"`
	Detail           string `json:"detail,omitempty"`
}

// ReindexableFormat is an optional FormatDriver capability allowing asynchronous
// metadata reconstruction (e.g. Maven maven-metadata.xml, Helm index.yaml).
type ReindexableFormat interface {
	ReindexRepository(ctx context.Context, rt Runtime, repo domain.Repository) (ReindexResult, error)
}

// ReindexMetadataWriter publishes generated metadata from an active repository
// reindex. The bytes are accounted for independently of the upload quota check.
type ReindexMetadataWriter interface {
	PutReindexMetadata(context.Context, PutAssetRequest) (domain.Asset, error)
}

type ReindexMetadataStore interface {
	QuotaAwareArtifactStore
	WriteReindexMetadata(context.Context, domain.Asset) (domain.Asset, int64, error)
}

// RepositoryReindexer is the optional repository index rebuild capability.
type RepositoryReindexer = ReindexableFormat

// QuotaAwareArtifactStore is an optional ArtifactStore capability that enforces repository
// hard capacity quotas atomically inside the asset write transaction.
type QuotaAwareArtifactStore interface {
	UpsertAssetWithQuota(ctx context.Context, asset domain.Asset, quotaBytes int64) (domain.Asset, int64, error)
}

// JobLeaseContext ties a worker's write to the claim that produced it.
func JobLeaseContext(ctx context.Context, job domain.AsyncJob) context.Context {
	return context.WithValue(ctx, jobLeaseKey{}, jobLease{job.LockedBy, job.Attempts})
}

type jobLeaseKey struct{}
type jobLease struct {
	workerID string
	attempt  int
}

func JobLeaseFromContext(ctx context.Context) (string, int) {
	lease, _ := ctx.Value(jobLeaseKey{}).(jobLease)
	return lease.workerID, lease.attempt
}

type MaintenanceJobPayload struct {
	PreviewPolicyVersion   *time.Time `json:"previewPolicyVersion,omitempty"`
	ScheduledPolicyVersion *time.Time `json:"scheduledPolicyVersion,omitempty"`
	DryRun                 bool       `json:"dryRun,omitempty"`
	Limit                  int        `json:"limit,omitempty"`
	PendingBlobsOnly       bool       `json:"pendingBlobsOnly,omitempty"`
}

type pendingBlobGCKey struct{}

func WithPendingBlobGC(ctx context.Context) context.Context {
	return context.WithValue(ctx, pendingBlobGCKey{}, true)
}

func IsPendingBlobGC(ctx context.Context) bool {
	pending, _ := ctx.Value(pendingBlobGCKey{}).(bool)
	return pending
}

type WebhookJobPayload struct {
	EventID       WebhookEventID   `json:"eventId,omitzero"`
	WebhookID     domain.WebhookID `json:"webhookId"`
	EventAction   string           `json:"eventAction"`
	Payload       json.RawMessage  `json:"payload"`
	TargetVersion int64            `json:"targetVersion,omitempty"`
}

type MigrationJobPayload struct {
	MigrationJobID  domain.MigrationJobID `json:"migrationJobId"`
	CutoverRevision int64                 `json:"cutoverRevision,omitempty"`
}

// RepositoryAssetWalker allows maintenance operations to enumerate all matching asset pages.
type RepositoryAssetWalker interface {
	WalkRepositoryAssets(ctx context.Context, id domain.RepoID, prefix string, visit func(domain.Asset) error) error
}

func WalkRepositoryAssets(ctx context.Context, rt Runtime, id domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	if walker, ok := rt.(RepositoryAssetWalker); ok {
		return walker.WalkRepositoryAssets(ctx, id, prefix, visit)
	}
	assets, err := rt.ListAssets(ctx, id, prefix, 10000)
	if err != nil {
		return err
	}
	for _, asset := range assets {
		if err := visit(asset); err != nil {
			return err
		}
	}
	return nil
}

// MigrationJobQueue commits the migration record and its runnable job together.
type MigrationJobQueue interface {
	QueueMigrationJob(ctx context.Context, migration domain.MigrationJob, job domain.AsyncJob, resume bool) (domain.MigrationJob, error)
}
