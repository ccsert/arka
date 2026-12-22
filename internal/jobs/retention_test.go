package jobs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type retentionQueue struct {
	spi.OperationsStore
	policies []domain.RetentionPolicy
	jobs     []domain.AsyncJob
}

func (q *retentionQueue) ListRetentionPolicies(context.Context) ([]domain.RetentionPolicy, error) {
	return q.policies, nil
}

func (q *retentionQueue) EnqueueAsyncJob(_ context.Context, j domain.AsyncJob) (domain.AsyncJob, error) {
	q.jobs = append(q.jobs, j)
	return j, nil
}

func TestRetentionSchedulerPinsAutomaticPoliciesOnly(t *testing.T) {
	automatic := domain.RetentionPolicy{RepoID: domain.NewRepoID(), Enabled: true, UpdatedAt: time.Now().UTC()}
	q := &retentionQueue{policies: []domain.RetentionPolicy{
		{RepoID: domain.NewRepoID(), Enabled: true, ManualOnly: true},
		{RepoID: domain.NewRepoID()}, automatic,
	}}
	w := NewWorker(Options{Policies: q, Store: q})
	defer w.cancel()
	if err := w.enqueueRetention(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(q.jobs) != 1 || q.jobs[0].Kind != domain.JobKindRetentionRun || q.jobs[0].RepoID == nil || *q.jobs[0].RepoID != automatic.RepoID {
		t.Fatalf("unexpected retention queue: %+v", q.jobs)
	}
	var input spi.MaintenanceJobPayload
	if err := json.Unmarshal(q.jobs[0].Payload, &input); err != nil {
		t.Fatal(err)
	}
	if input.ScheduledPolicyVersion == nil || !input.ScheduledPolicyVersion.Equal(automatic.UpdatedAt) || input.DryRun {
		t.Fatalf("missing policy version: %+v", input)
	}
	// Old jobs, including queued manual deletions, cannot run under a newer policy.
	legacy := q.jobs[0]
	legacy.Payload = json.RawMessage(`{}`)
	if _, err := w.execute(t.Context(), legacy); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("unbound job: %v", err)
	}
}
