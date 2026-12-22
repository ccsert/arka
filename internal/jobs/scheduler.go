package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

func (w *Worker) schedule(key string, interval time.Duration, enqueue func(context.Context) error) {
	backoff := min(interval, w.opts.PollInterval)
	for {
		// Each acquisition uses a unique holder so even the same replica must wait for expiry.
		holder := w.id + ":" + uuid.NewString()
		ok, err := w.opts.Store.TryAcquireLease(w.ctx, key, holder, interval)
		if ok {
			err = enqueue(w.ctx)
		}
		if err != nil && w.ctx.Err() == nil {
			slog.Error("schedule cluster maintenance", "key", key, "error", err)
		}
		delay := backoff
		if ok {
			delay = interval
			backoff = min(interval, w.opts.PollInterval)
		} else {
			backoff = min(backoff*2, interval, time.Minute)
		}
		select {
		case <-time.After(delay):
		case <-w.ctx.Done():
			return
		}
	}
}

func (w *Worker) enqueueRetention(ctx context.Context) error {
	policies, err := w.opts.Policies.ListRetentionPolicies(ctx)
	if err != nil {
		return err
	}
	var failures error
	for _, policy := range policies {
		if !policy.Enabled || policy.ManualOnly {
			continue
		}
		payload, err := json.Marshal(spi.MaintenanceJobPayload{ScheduledPolicyVersion: &policy.UpdatedAt})
		if err != nil {
			return err
		}
		_, err = w.opts.Store.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindRetentionRun, RepoID: &policy.RepoID, Payload: payload})
		failures = errors.Join(failures, err)
	}
	return failures
}

func (w *Worker) enqueueGC(ctx context.Context) error {
	_, err := w.opts.Store.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindBlobGC})
	return err
}
