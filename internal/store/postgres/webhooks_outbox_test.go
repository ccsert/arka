package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/spi"
	storagefs "github.com/ccsert/arka/internal/storage/fs"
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
	blobs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kernel := publicationKernel(t, publisher, repo, blobs)
	makeRequest := func() spi.PutAssetRequest {
		return spi.PutAssetRequest{Repository: repo, RelPath: "example", Body: strings.NewReader("outbox-fixture")}
	}
	aborted := errors.New("publication aborted")
	ctx = auth.WithRequestID(auth.WithPrincipal(ctx, domain.Principal{Username: "publisher", Role: domain.RoleAdmin, Authenticated: true}), "original-request")
	for _, abort := range []bool{true, false} {
		commit, err := kernel.PrepareAsset(ctx, makeRequest())
		if err != nil {
			t.Fatal(err)
		}
		err = kernel.WithPublication(ctx, repo.ID, func(tx context.Context) error {
			if _, err := commit(tx); err != nil {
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
	dispatcher := webhooks.NewDispatcher(store, true)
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

func TestLiveWebhookOutboxMarksIndividualEventsAndPreservesRequestMetadata(t *testing.T) {
	store, hosted, _ := publicationFixture(t, "raw")
	ctx := t.Context()
	if _, err := store.pool.Exec(ctx, "UPDATE repositories SET write_policy='allow_once' WHERE id=$1", hosted.ID); err != nil {
		t.Fatal(err)
	}
	hosted.WritePolicy = domain.WriteOnce
	proxy, err := store.CreateRepository(ctx, domain.Repository{
		Name: hosted.Name + "-proxy", PoolID: hosted.PoolID, Format: "raw", Type: domain.RepoTypeProxy, Online: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.DeleteRepository(ctx, proxy.ID)
	hook, err := store.CreateWebhook(ctx, domain.Webhook{
		Name: hosted.Name, URL: "https://example.invalid", Enabled: true, Events: []string{"asset.published"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = store.pool.Exec(ctx, "DELETE FROM async_jobs WHERE payload->>'webhookId'=$1", hook.ID.String())
		_ = store.DeleteWebhook(ctx, hook.ID)
	}()
	blobs, err := storagefs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bus := events.NewBus()
	kernel := core.NewKernel(core.KernelOptions{
		Store: store, DefaultPoolID: hosted.PoolID, DefaultBlobStore: blobs, Events: bus,
	})
	defer kernel.Shutdown(context.Background())
	dispatcher := webhooks.NewDispatcher(store, false)
	dispatcher.SetEnqueuer(store)
	dispatcher.Attach(bus)
	defer dispatcher.Shutdown(context.Background())

	publisher := auth.WithPrincipal(ctx, domain.Principal{Role: domain.RoleAdmin, Username: "publisher", Authenticated: true})
	var first domain.Asset
	for i, requestID := range []string{"first", "retry"} {
		asset, err := kernel.PutAsset(auth.WithRequestID(publisher, requestID), spi.PutAssetRequest{
			Repository: hosted, RelPath: "write-once", Body: strings.NewReader("same contents"),
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = asset
		} else if asset.ID != first.ID || !asset.UpdatedAt.Equal(first.UpdatedAt) {
			t.Fatalf("test did not exercise a write-once no-op: %+v / %+v", first, asset)
		}
	}
	proxied, err := kernel.PutAsset(auth.WithRequestID(ctx, "proxy-request"), spi.PutAssetRequest{
		Repository: proxy, RelPath: "cached", Body: strings.NewReader("upstream contents"), IsProxyCache: true,
	})
	if err != nil || proxied.Uploader != "proxy" {
		t.Fatalf("proxy cache write: %+v, %v", proxied, err)
	}
	busID := spi.NewWebhookEventID()
	bus.Publish(ctx, spi.Event{
		ID: busID, Action: "asset.published", Actor: "bus-actor", RequestID: "bus-request",
	})
	want := map[string]string{
		"first": "publisher", "retry": "publisher", "proxy-request": "anonymous", "bus-request": "bus-actor",
	}
	rows, err := store.pool.Query(ctx, "SELECT payload FROM async_jobs WHERE payload->>'webhookId'=$1", hook.ID.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := make(map[spi.WebhookEventID]bool)
	for rows.Next() {
		var input spi.WebhookJobPayload
		var event spi.WebhookEventPayload
		if err := rows.Scan(&input); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(input.Payload, &event); err != nil {
			t.Fatal(err)
		}
		if input.EventID.IsZero() || seen[input.EventID] || want[event.RequestID] != event.Actor || event.Actor == "" {
			t.Fatalf("unexpected or repeated event: %+v, %+v", input, event)
		}
		if event.RequestID == "bus-request" && input.EventID != busID {
			t.Fatalf("post-commit fallback changed the event ID: %s", input.EventID)
		}
		seen[input.EventID] = true
		delete(want, event.RequestID)
	}
	if rows.Err() != nil || len(want) != 0 {
		t.Fatalf("missing events %v: %v", want, rows.Err())
	}
}

type failingDeleteOutbox struct {
	*Store
	fail    bool
	failure error
}

func (s *failingDeleteOutbox) EnqueuePublicationEvent(ctx context.Context, ev spi.Event) error {
	if s.fail && ev.Action == "asset.deleted" {
		return s.failure
	}
	return s.Store.EnqueuePublicationEvent(ctx, ev)
}

func TestLiveWebhookDeleteCommitsAuditAndOutboxAtomically(t *testing.T) {
	store, repo, _ := publicationFixture(t, "raw")
	ctx := t.Context()
	require := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hook, err := store.CreateWebhook(ctx, domain.Webhook{
		Name: repo.Name, URL: "https://receiver.example", Enabled: true, Events: []string{"asset.deleted"},
		RepositoryIDs: []domain.RepoID{repo.ID}, Formats: []string{repo.Format},
	})
	require(t, err)
	t.Cleanup(func() {
		cleanup := context.Background()
		_, err := store.pool.Exec(cleanup, "DELETE FROM async_jobs WHERE payload->>'webhookId'=$1", hook.ID.String())
		require(t, err)
		_, err = store.pool.Exec(cleanup, "DELETE FROM audit_events WHERE request_id LIKE $1", repo.ID.String()+"/%")
		require(t, err)
		require(t, store.DeleteWebhook(cleanup, hook.ID))
	})
	blobs, err := storagefs.New(t.TempDir())
	require(t, err)
	bus := events.NewBus()
	failedOutbox := errors.New("test outbox write failure")
	wrapped := &failingDeleteOutbox{Store: store, failure: failedOutbox}
	kernel := core.NewKernel(core.KernelOptions{Store: wrapped, DefaultPoolID: repo.PoolID, DefaultBlobStore: blobs, Events: bus})
	t.Cleanup(func() { require(t, kernel.Shutdown(context.Background())) })
	dispatcher := webhooks.NewDispatcher(store, false)
	dispatcher.SetEnqueuer(store)
	dispatcher.Attach(bus)
	t.Cleanup(func() { require(t, dispatcher.Shutdown(context.Background())) })
	var deletedEvents []spi.Event
	bus.Subscribe(func(_ context.Context, ev spi.Event) {
		if ev.Action == "asset.deleted" {
			deletedEvents = append(deletedEvents, ev)
		}
	})
	principal := domain.Principal{Authenticated: true, Role: domain.RoleAdmin, Username: "delete-test"}
	abort := errors.New("test publication rolled back")
	for _, tc := range []struct {
		name                      string
		standalone, outboxFailure bool
		wantError                 error
	}{
		{"standalone", true, false, nil},
		{"rolled-back-publication", false, false, abort},
		{"committed-publication", false, false, nil},
		{"standalone-outbox-failure", true, true, failedOutbox},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := "delete/" + tc.name
			requestID := repo.ID.String() + "/" + tc.name
			request := auth.WithRequestID(auth.WithPrincipal(ctx, principal), requestID)
			_, err := kernel.PutAsset(request, spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader(path)})
			require(t, err)
			before := len(deletedEvents)
			wrapped.fail = tc.outboxFailure
			if tc.standalone {
				err = kernel.DeleteAsset(request, repo, path)
			} else {
				err = kernel.WithPublication(request, repo.ID, func(tx context.Context) error {
					if err := kernel.DeleteAsset(tx, repo, path); err != nil {
						return err
					}
					_, err := store.GetAssetByPath(tx, repo.ID, path)
					if !domain.IsCode(err, domain.ErrCodeNotFound) || len(deletedEvents) != before {
						t.Fatalf("delete was not isolated or was published before commit: %v", err)
					}
					return tc.wantError
				})
			}
			if !errors.Is(err, tc.wantError) {
				t.Fatalf("delete error = %v, want %v", err, tc.wantError)
			}
			var audits, jobs int
			require(t, store.pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE action='asset.deleted' AND request_id=$1", requestID).Scan(&audits))
			require(t, store.pool.QueryRow(ctx, `SELECT count(*) FROM async_jobs WHERE kind='webhook_delivery'
     AND payload->>'webhookId'=$1 AND payload->'payload'->>'requestId'=$2`, hook.ID.String(), requestID).Scan(&jobs))
			_, err = store.GetAssetByPath(ctx, repo.ID, path)
			if tc.wantError != nil {
				require(t, err)
				if audits != 0 || jobs != 0 || len(deletedEvents) != before {
					t.Fatalf("rollback left audit=%d, outbox=%d, events=%d", audits, jobs, len(deletedEvents)-before)
				}
				return
			}
			if !domain.IsCode(err, domain.ErrCodeNotFound) || audits != 1 || jobs != 1 || len(deletedEvents) != before+1 {
				t.Fatalf("committed delete has asset error=%v, audit=%d, outbox=%d, events=%d", err, audits, jobs, len(deletedEvents)-before)
			}
			ev := deletedEvents[before]
			if !ev.AuditPersisted || !ev.WebhookPersisted || ev.RepositoryID != repo.ID || ev.ID.IsZero() {
				t.Fatalf("committed event did not carry durable metadata: %+v", ev)
			}
		})
	}
}
