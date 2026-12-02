package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/webhooks"
)

type shutdownWebhookStore struct {
	spi.WebhookStore
	hook    domain.Webhook
	persist func(context.Context, domain.WebhookDelivery) error
}

func (s shutdownWebhookStore) ListWebhooks(context.Context) ([]domain.Webhook, error) {
	return []domain.Webhook{s.hook}, nil
}

func (s shutdownWebhookStore) InsertWebhookDelivery(ctx context.Context, delivery domain.WebhookDelivery) error {
	return s.persist(ctx, delivery)
}

func TestShutdownDrainsWebhookAttemptBeforeClosingPostgres(t *testing.T) {
	for _, test := range []struct {
		name        string
		waitForStop bool
	}{
		{name: "reserves time for canceled HTTP attempt"},
		{name: "joins database write after canceling its context", waitForStop: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			requested := make(chan struct{})
			receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				close(requested)
				select {
				case <-r.Context().Done():
				case <-ctx.Done():
				}
			}))
			defer receiver.Close()
			defer cancel()

			writing := make(chan struct{})
			dbCanceled := make(chan struct{})
			release, finishWrite := context.WithCancel(ctx)
			defer finishWrite()
			written := make(chan struct{})
			store := shutdownWebhookStore{
				hook: domain.Webhook{ID: domain.NewWebhookID(), URL: receiver.URL, Events: []string{"*"}, Enabled: true},
				persist: func(writeCtx context.Context, delivery domain.WebhookDelivery) error {
					defer close(written)
					if delivery.Success {
						t.Error("the attempt should record HTTP cancellation")
					}
					close(writing)
					if test.waitForStop {
						<-writeCtx.Done()
						close(dbCanceled)
					}
					<-release.Done()
					return writeCtx.Err()
				},
			}
			dispatcher := webhooks.NewDispatcher(store, webhooks.NewSafeHTTPClient(true))
			bus := events.NewBus()
			dispatcher.Attach(bus)
			bus.Publish(ctx, spi.Event{Action: "asset.published"})
			await := func(done <-chan struct{}, name string) {
				t.Helper()
				if err := waitForShutdown(ctx, done); err != nil {
					t.Fatalf("waiting for %s: %v", name, err)
				}
			}
			await(requested, "webhook request")

			closed := make(chan struct{})
			dispatcherResult := make(chan error, 1)
			lifecycle := serverLifecycle{
				webhooks: func(ctx context.Context) error {
					err := dispatcher.Shutdown(ctx)
					dispatcherResult <- err
					return err
				},
				postgres: func() {
					defer close(closed)
					select {
					case <-written:
					default:
						t.Error("PostgreSQL closed before the webhook attempt write returned")
					}
				},
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				lifecycle.shutdown(time.Second, time.Second, 350*time.Millisecond)
			}()
			await(writing, "attempt persistence after HTTP cancellation")
			if test.waitForStop {
				await(dbCanceled, "database cancellation at the deadline")
			}
			select {
			case <-closed:
				t.Fatal("PostgreSQL closed while the attempt write was in progress")
			case <-time.After(25 * time.Millisecond):
			}
			finishWrite()
			await(closed, "PostgreSQL close")
			await(done, "lifecycle shutdown")
			err := <-dispatcherResult
			if test.waitForStop && !errors.Is(err, context.DeadlineExceeded) || !test.waitForStop && err != nil {
				t.Fatalf("unexpected dispatcher shutdown result: %v", err)
			}
		})
	}
}
