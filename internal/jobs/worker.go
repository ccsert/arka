package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

type Maintenance interface {
	PreviewBindingJob(context.Context, domain.Principal, domain.AsyncJobID, spi.BindingImpactRequest) (spi.BindingImpactResult, error)
	PreviewJob(context.Context, domain.Principal, domain.AsyncJob, *time.Time) (spi.RetentionPreviewProgress, error)
	RunScheduled(context.Context, domain.Principal, domain.AsyncJob, time.Time) (domain.RetentionRunResult, error)
	RunBlobGC(context.Context, domain.Principal, bool, int) (domain.BlobGCResult, error)
}

type RepositoryOperations interface {
	ReindexRepository(context.Context, domain.Principal, domain.RepoID) (spi.ReindexResult, error)
	ExecuteMigrationJobByID(context.Context, domain.MigrationJobID, string) error
}

type Webhooks interface {
	DeliverQueued(context.Context, spi.WebhookJobPayload) (domain.WebhookDelivery, error)
}

type RetentionPolicies interface {
	ListRetentionPolicies(context.Context) ([]domain.RetentionPolicy, error)
}

type SecurityScanner interface {
	ExecuteScanJob(context.Context, spi.ScanJobPayload) (domain.VulnerabilityScan, error)
}

type Options struct {
	ObserveAttempt                func(domain.AsyncJobKind, error, time.Duration)
	SecurityScanner               SecurityScanner
	Store                         spi.OperationsStore
	Maintenance                   Maintenance
	Repositories                  RepositoryOperations
	Webhooks                      Webhooks
	Policies                      RetentionPolicies
	ReplicaID                     string
	Concurrency                   int
	PollInterval, LeaseTTL        time.Duration
	RetentionInterval, GCInterval time.Duration
}

type jobNotifications interface {
	ListenForJobs(context.Context, func()) error
	NextJobDelay(context.Context, time.Duration) (time.Duration, error)
}

type Worker struct {
	notifications jobNotifications
	opts          Options
	id            string
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	wg            sync.WaitGroup
	done          chan struct{}
	started       bool
}

func NewWorker(opts Options) *Worker {
	if opts.PollInterval <= 0 {
		opts.PollInterval = time.Second
	}
	if opts.LeaseTTL <= 0 {
		opts.LeaseTTL = 30 * time.Second
	}
	opts.Concurrency = max(1, opts.Concurrency)
	ctx, cancel := context.WithCancel(context.Background())
	notify, _ := opts.Store.(jobNotifications)
	return &Worker{notifications: notify, opts: opts, id: opts.ReplicaID + ":" + uuid.NewString(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
}

func (w *Worker) Start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.started || w.ctx.Err() != nil {
		return
	}
	w.started = true
	wakes := make([]chan struct{}, w.opts.Concurrency)
	for i := range w.opts.Concurrency {
		id := fmt.Sprintf("%s:%d", w.id, i)
		wake := make(chan struct{}, 1)
		wakes[i] = wake
		w.wg.Go(func() { w.work(id, wake) })
	}
	if w.notifications != nil {
		w.wg.Go(func() { w.listen(wakes) })
	}
	if previews, ok := w.opts.Store.(interface{ PruneRetentionPreviews(context.Context) error }); ok {
		w.wg.Go(func() { w.schedule("schedule:preview-expiry", time.Hour, previews.PruneRetentionPreviews) })
	}
	if sampler, ok := w.opts.Store.(interface{ SampleStorageUsage(context.Context) error }); ok {
		w.wg.Go(func() { w.schedule("schedule:pool-usage", time.Hour, sampler.SampleStorageUsage) })
	}
	if w.opts.RetentionInterval > 0 {
		if daily, ok := w.opts.Policies.(interface{ EnqueueDailyRetention(context.Context) error }); ok {
			w.wg.Go(func() { w.schedule("schedule:shared-retention", time.Minute, daily.EnqueueDailyRetention) })
		}
		w.wg.Go(func() { w.schedule("schedule:retention", w.opts.RetentionInterval, w.enqueueRetention) })
	}
	if w.opts.GCInterval > 0 {
		w.wg.Go(func() { w.schedule("schedule:blob_gc", w.opts.GCInterval, w.enqueueGC) })
		if retries, ok := w.opts.Store.(interface{ EnqueueDueBlobGC(context.Context) error }); ok {
			w.wg.Go(func() {
				w.schedule("schedule:blob_gc_retry", min(30*time.Second, w.opts.GCInterval), retries.EnqueueDueBlobGC)
			})
		}
	}
	go w.wait()
}

func (w *Worker) wait() {
	w.wg.Wait()
	close(w.done)
}

func (w *Worker) Shutdown(ctx context.Context) error {
	w.mu.Lock()
	w.cancel()
	started := w.started
	w.mu.Unlock()
	if !started {
		return nil
	}
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *Worker) listen(wakes []chan struct{}) {
	backoff := time.Second
	for w.ctx.Err() == nil {
		err := w.notifications.ListenForJobs(w.ctx, func() {
			backoff = time.Second
			for _, wake := range wakes {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		})
		if w.ctx.Err() != nil {
			return
		}
		slog.Warn("reconnecting job listener", "error", err)
		select {
		case <-w.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (w *Worker) work(id string, wake <-chan struct{}) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for w.ctx.Err() == nil {
		select {
		case <-w.ctx.Done():
			return
		case <-timer.C:
		case <-wake:
		}
		job, ok, err := w.opts.Store.ClaimNextAsyncJob(w.ctx, id, w.opts.LeaseTTL)
		if err != nil && w.ctx.Err() == nil {
			slog.Error("claim async job", "error", err)
		}
		if ok {
			w.run(job)
			timer.Reset(0)
		} else {
			delay := w.opts.PollInterval
			if w.notifications != nil && err == nil {
				fallback := max(30*time.Second, w.opts.PollInterval)
				if next, e := w.notifications.NextJobDelay(w.ctx, fallback); e == nil {
					delay = next
				}
			}
			timer.Reset(delay)
		}
	}
}

func (w *Worker) run(job domain.AsyncJob) {
	ctx := spi.JobLeaseContext(w.ctx, job)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
	var heartbeat sync.WaitGroup
	heartbeat.Go(func() { w.heartbeat(heartbeatCtx, job, cancel) })
	defer func() {
		stopHeartbeat()
		heartbeat.Wait()
	}()

	var result json.RawMessage
	var err error
	if job.Attempts > job.MaxAttempts {
		err = domain.InvalidState("job lease expired after the final attempt")
	} else {
		started := time.Now()
		result, err = w.execute(runCtx, job)
		if w.opts.ObserveAttempt != nil {
			w.opts.ObserveAttempt(job.Kind, err, time.Since(started))
		}
	}
	if runCtx.Err() != nil {
		return
	}
	if err != nil {
		delay := retryDelay(job.Attempts)
		var throttled interface{ RetryAfter() time.Duration }
		if errors.As(err, &throttled) {
			delay = max(delay, throttled.RetryAfter())
		}
		err = w.opts.Store.FailAsyncJob(ctx, job.ID, err.Error(), time.Now().Add(delay), job.Attempts >= job.MaxAttempts)
	} else {
		err = w.opts.Store.CompleteAsyncJob(ctx, job.ID, result)
	}
	if err != nil && !domain.IsCode(err, domain.ErrCodeConflict) && ctx.Err() == nil {
		slog.Error("persist async job outcome", "jobId", job.ID, "error", err)
	}
}

func (w *Worker) heartbeat(ctx context.Context, job domain.AsyncJob, cancelRun context.CancelFunc) {
	interval := max(w.opts.LeaseTTL/3, time.Microsecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			checkCtx, cancel := context.WithTimeout(ctx, interval)
			err := w.opts.Store.ExtendAsyncJobLease(checkCtx, job.ID, job.LockedBy, w.opts.LeaseTTL)
			cancel()
			if err != nil {
				cancelRun()
				return
			}
		}
	}
}

func retryDelay(attempt int) time.Duration {
	return min(5*time.Second<<min(max(attempt-1, 0), 7), 10*time.Minute)
}

func encodeResult[T any](result T, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(result)
}

func (w *Worker) execute(ctx context.Context, job domain.AsyncJob) (json.RawMessage, error) {
	actor := domain.Principal{Username: job.CreatedBy, Role: domain.RoleAdmin, Authenticated: true}
	ctx = auth.WithPrincipal(ctx, actor)
	switch job.Kind {
	case domain.JobKindBlobGC, domain.JobKindRetentionRun, domain.JobKindMetadataReindex:
		return w.executeMaintenance(ctx, job, actor)
	case domain.JobKindRetentionImpact:
		if w.opts.Maintenance == nil {
			return nil, domain.InvalidState("retention unavailable")
		}
		var input spi.BindingImpactRequest
		if err := json.Unmarshal(job.Payload, &input); err != nil {
			return nil, err
		}
		return encodeResult(w.opts.Maintenance.PreviewBindingJob(ctx, actor, job.ID, input))
	case domain.JobKindWebhookDelivery:
		var input spi.WebhookJobPayload
		if err := json.Unmarshal(job.Payload, &input); err != nil {
			return nil, err
		}
		if input.EventID.IsZero() {
			input.EventID = spi.WebhookEventID{UUID: job.ID.UUID}
		}
		delivery, err := w.opts.Webhooks.DeliverQueued(ctx, input)
		return encodeResult(struct {
			DeliveryID string `json:"deliveryId"`
			StatusCode int    `json:"statusCode"`
		}{delivery.ID.String(), delivery.StatusCode}, err)
	case domain.JobKindVulnerabilityScan:
		if w.opts.SecurityScanner == nil {
			return nil, domain.InvalidState("vulnerability scanner unavailable")
		}
		var input spi.ScanJobPayload
		if err := json.Unmarshal(job.Payload, &input); err != nil {
			return nil, err
		}
		if input.ScanID.UUID != job.ID.UUID || job.RepoID == nil || input.RepoID != *job.RepoID {
			return nil, domain.InvalidInput("scan job scope mismatch")
		}
		_, err := w.opts.SecurityScanner.ExecuteScanJob(ctx, input)
		return encodeResult(struct {
			ScanID domain.VulnerabilityScanID `json:"scanId"`
		}{input.ScanID}, err)
	case domain.JobKindMigrationSync:
		var input spi.MigrationJobPayload
		if err := json.Unmarshal(job.Payload, &input); err != nil {
			return nil, err
		}
		if input.MigrationJobID.IsZero() {
			return nil, domain.InvalidInput("migration job ID required")
		}
		ok, err := w.opts.Store.TryWithAdvisoryLock(ctx, "migration_sync:"+input.MigrationJobID.String(), func(ctx context.Context) error {
			return w.opts.Repositories.ExecuteMigrationJobByID(spi.WithCutoverRevision(ctx, input.CutoverRevision), input.MigrationJobID, job.CreatedBy)
		})
		if !ok && err == nil {
			err = domain.Conflict("migration is already running")
		}
		return encodeResult(input, err)
	default:
		return nil, domain.InvalidInput("unsupported async job kind")
	}
}

func (w *Worker) executeMaintenance(ctx context.Context, job domain.AsyncJob, actor domain.Principal) (json.RawMessage, error) {
	var input spi.MaintenanceJobPayload
	if err := json.Unmarshal(job.Payload, &input); err != nil {
		return nil, err
	}
	if job.Kind == domain.JobKindBlobGC {
		if input.PendingBlobsOnly {
			ctx = spi.WithPendingBlobGC(ctx)
		}
		got, err := w.opts.Maintenance.RunBlobGC(ctx, actor, input.DryRun, input.Limit)
		return encodeResult(struct {
			DryRun         bool  `json:"dryRun"`
			OrphanedBlobs  int64 `json:"orphanedBlobs"`
			DeletedBlobs   int64 `json:"deletedBlobs"`
			ReclaimedBytes int64 `json:"reclaimedBytes"`
		}{got.DryRun, got.OrphanedBlobs, got.DeletedBlobs, got.ReclaimedBytes}, err)
	}
	if job.RepoID == nil {
		return nil, domain.InvalidInput("repository ID required")
	}
	if job.Kind == domain.JobKindRetentionRun {
		var got domain.RetentionRunResult
		var err error
		switch {
		case input.DryRun:
			progress, err := w.opts.Maintenance.PreviewJob(ctx, actor, job, input.PreviewPolicyVersion)
			return encodeResult(progress, err)
		case input.ScheduledPolicyVersion != nil:
			got, err = w.opts.Maintenance.RunScheduled(ctx, actor, job, *input.ScheduledPolicyVersion)
		default:
			return nil, domain.Conflict("unconfirmed retention job; preview again")
		}
		return encodeResult(struct {
			RepoID         string   `json:"repoId"`
			DryRun         bool     `json:"dryRun"`
			EvaluatedCount int64    `json:"evaluatedCount"`
			DeletedAssets  int64    `json:"deletedAssets"`
			ReclaimedBytes int64    `json:"reclaimedBytes"`
			DeletedPaths   []string `json:"deletedPaths"`
		}{got.RepoID.String(), got.DryRun, got.EvaluatedCount, got.DeletedAssets, got.ReclaimedBytes, got.DeletedPaths}, err)
	}
	var result spi.ReindexResult
	ok, err := w.opts.Store.TryWithAdvisoryLock(ctx, "metadata_reindex:"+job.RepoID.String(), func(ctx context.Context) error {
		var err error
		result, err = w.opts.Repositories.ReindexRepository(ctx, actor, *job.RepoID)
		return err
	})
	if !ok && err == nil {
		err = domain.Conflict("repository metadata reindex is already running")
	}
	return encodeResult(result, err)
}
