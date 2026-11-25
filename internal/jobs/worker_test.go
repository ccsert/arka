package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type leaseTestStore struct {
	spi.OperationsStore
	claim     domain.AsyncJob
	claimed   atomic.Bool
	renewed   chan struct{}
	completed chan json.RawMessage
	extendErr error
}

func (s *leaseTestStore) ClaimNextAsyncJob(_ context.Context, workerID string, _ time.Duration) (domain.AsyncJob, bool, error) {
	if s.claimed.Swap(true) {
		return domain.AsyncJob{}, false, nil
	}
	job := s.claim
	job.LockedBy = workerID
	return job, true, nil
}

func (s *leaseTestStore) ExtendAsyncJobLease(ctx context.Context, _ domain.AsyncJobID, workerID string, _ time.Duration) error {
	owner, attempt := spi.JobLeaseFromContext(ctx)
	if owner != workerID || attempt != s.claim.Attempts {
		return errors.New("lease context does not identify the claim")
	}
	select {
	case s.renewed <- struct{}{}:
	default:
	}
	return s.extendErr
}

func (s *leaseTestStore) CompleteAsyncJob(_ context.Context, _ domain.AsyncJobID, result json.RawMessage) error {
	s.completed <- result
	return nil
}

type leaseTestMaintenance struct {
	Maintenance
	execute func(context.Context) (domain.BlobGCResult, error)
}

func (m leaseTestMaintenance) RunBlobGC(ctx context.Context, _ domain.Principal, _ bool, _ int) (domain.BlobGCResult, error) {
	return m.execute(ctx)
}

func TestWorkerRenewsLeaseAndCompletes(t *testing.T) {
	store := &leaseTestStore{claim: domain.AsyncJob{Kind: domain.JobKindBlobGC, Attempts: 1, MaxAttempts: 5, Payload: json.RawMessage("{}")},
		renewed: make(chan struct{}, 1), completed: make(chan json.RawMessage, 1)}
	w := NewWorker(Options{Store: store, LeaseTTL: time.Second, Maintenance: leaseTestMaintenance{
		execute: func(ctx context.Context) (domain.BlobGCResult, error) {
			select {
			case <-store.renewed:
				return domain.BlobGCResult{OrphanedBlobs: 7}, nil
			case <-ctx.Done():
				return domain.BlobGCResult{}, ctx.Err()
			}
		},
	}})
	w.Start()
	defer stopTestWorker(t, w)
	select {
	case result := <-store.completed:
		var out struct {
			OrphanedBlobs int `json:"orphanedBlobs"`
		}
		if err := json.Unmarshal(result, &out); err != nil || out.OrphanedBlobs != 7 {
			t.Fatalf("result %s: %v", result, err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not complete after renewing its lease")
	}
}

func TestWorkerCancelsExecutionWhenLeaseIsLost(t *testing.T) {
	store := &leaseTestStore{claim: domain.AsyncJob{Kind: domain.JobKindBlobGC, Attempts: 1, MaxAttempts: 5, Payload: json.RawMessage("{}")},
		renewed: make(chan struct{}, 1), completed: make(chan json.RawMessage, 1), extendErr: domain.Conflict("lost")}
	canceled := make(chan struct{})
	w := NewWorker(Options{Store: store, LeaseTTL: 100 * time.Millisecond, Maintenance: leaseTestMaintenance{
		execute: func(ctx context.Context) (domain.BlobGCResult, error) {
			<-ctx.Done()
			close(canceled)
			return domain.BlobGCResult{}, nil
		},
	}})
	w.Start()
	defer stopTestWorker(t, w)
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not cancel execution after losing its lease")
	}
	stopTestWorker(t, w)
	select {
	case <-store.completed:
		t.Fatal("worker wrote a result for a lost lease")
	default:
	}
}

func stopTestWorker(t *testing.T, w *Worker) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := w.Shutdown(ctx); err != nil {
		t.Error(err)
	}
}

func TestRetryDelay(t *testing.T) {
	for _, tc := range []struct {
		attempt int
		delay   time.Duration
	}{
		{1, 5 * time.Second}, {2, 10 * time.Second}, {7, 320 * time.Second}, {8, 10 * time.Minute}, {50, 10 * time.Minute},
	} {
		if got := retryDelay(tc.attempt); got != tc.delay {
			t.Errorf("attempt %d: got %s, want %s", tc.attempt, got, tc.delay)
		}
	}
}
