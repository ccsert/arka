package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/webhooks"
)

type loseFirstAttemptRecord struct {
	*Store
	attempts atomic.Int32
}

func (s *loseFirstAttemptRecord) RecordWebhookAttempt(ctx context.Context, d domain.WebhookDelivery, eventID spi.WebhookEventID) error {
	if s.attempts.Add(1) == 1 {
		return errors.New("simulated local recording outage after HTTP response")
	}
	return s.Store.RecordWebhookAttempt(ctx, d, eventID)
}

func TestLiveWebhookOutboxSurvivesRestartAndDeduplicates(t *testing.T) {
	producer, repo, dsn := publicationFixture(t, "raw")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Keep fixture cleanup independent from the producer connection pool being closed.
	publisher, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	type requestIDs struct{ event, attempt string }
	requests := make(chan requestIDs, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- requestIDs{r.Header.Get(webhooks.HeaderEventID), r.Header.Get(webhooks.HeaderAttemptID)}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	hook, err := producer.CreateWebhook(ctx, domain.Webhook{
		Name: repo.Name, URL: server.URL, Enabled: true, Events: []string{" asset.* ", "asset.published"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		if _, err := producer.pool.Exec(cleanup, "DELETE FROM async_jobs WHERE kind='webhook_delivery' AND payload->>'webhookId'=$1", hook.ID.String()); err != nil {
			t.Error(err)
		}
		if err := producer.DeleteWebhook(cleanup, hook.ID); err != nil {
			t.Error(err)
		}
	})
	blob, err := publisher.UpsertBlob(ctx, domain.Blob{PoolID: repo.PoolID, SHA256: "outbox-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	asset := domain.Asset{RepoID: repo.ID, BlobID: blob.ID, Path: "example", SHA256: blob.SHA256, Uploader: "publisher"}
	aborted := errors.New("publication aborted")
	ctx = spi.WithPublicationEventMetadata(ctx, "publisher", "original-request")
	for _, abort := range []bool{true, false} {
		err = publisher.WithPublication(ctx, repo.ID, func(tx context.Context) error {
			if _, err := publisher.UpsertAsset(tx, asset); err != nil {
				return err
			}
			if abort {
				return aborted
			}
			return nil
		})
		if abort && !errors.Is(err, aborted) || !abort && err != nil {
			t.Fatalf("abort=%v: %v", abort, err)
		}
	}
	publisher.Close()

	consumer, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer consumer.Close()
	var queuedID domain.AsyncJobID
	var payload json.RawMessage
	if err := consumer.pool.QueryRow(ctx, "SELECT id,payload FROM async_jobs WHERE kind='webhook_delivery' AND payload->>'webhookId'=$1", hook.ID.String()).Scan(&queuedID, &payload); err != nil {
		t.Fatal(err)
	}
	var input spi.WebhookJobPayload
	if err := json.Unmarshal(payload, &input); err != nil || input.EventID.IsZero() {
		t.Fatalf("invalid persisted payload %s: %v", payload, err)
	}
	var event webhooks.EventPayload
	if err := json.Unmarshal(input.Payload, &event); err != nil || event.Action != "asset.published" || event.Actor != "publisher" || event.RequestID != "original-request" {
		t.Fatalf("invalid persisted event %s: %v", input.Payload, err)
	}
	for range 2 {
		if err := consumer.EnqueueWebhookEvent(ctx, input.EventID, input.EventAction, "publisher", input.Payload); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := consumer.pool.QueryRow(ctx, "SELECT count(*) FROM async_jobs WHERE kind='webhook_delivery' AND payload->>'webhookId'=$1", hook.ID.String()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("rollback, overlapping subscriptions, or repeated enqueues leaked jobs: %d, %v", count, err)
	}

	store := &loseFirstAttemptRecord{Store: consumer}
	dispatcher := webhooks.NewDispatcher(store, server.Client())
	defer func() {
		if err := dispatcher.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	worker := jobs.NewWorker(jobs.Options{Store: consumer, Webhooks: dispatcher, PollInterval: 30 * time.Millisecond})
	worker.Start()
	defer func() {
		if err := worker.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	var first, second requestIDs
	for _, received := range []*requestIDs{&first, &second} {
		select {
		case *received = <-requests:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if first.event != input.EventID.String() || first.event != second.event || first.attempt == "" || second.attempt == "" || first.attempt == second.attempt {
		t.Fatalf("unexpected event/attempt headers across retry: %+v and %+v", first, second)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		job, err := consumer.GetAsyncJob(ctx, queuedID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == domain.JobStatusSucceeded && job.Attempts == 2 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("job did not complete after retry: %s, attempts %d", job.Status, job.Attempts)
		case <-ticker.C:
		}
	}
	deliveries, err := consumer.ListWebhookDeliveries(ctx, hook.ID, 10)
	if err != nil || len(deliveries) != 1 || deliveries[0].ID.String() != second.attempt {
		t.Fatalf("unexpected attempt history: %+v, %v", deliveries, err)
	}
}
