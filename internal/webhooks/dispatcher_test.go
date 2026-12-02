package webhooks

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/spi"
)

type memWebhookStore struct {
	spi.WebhookStore
	mu         sync.RWMutex
	webhooks   map[domain.WebhookID]domain.Webhook
	deliveries map[domain.WebhookDeliveryID]domain.WebhookDelivery
	order      []domain.WebhookDeliveryID
}

func newMemWebhookStore() *memWebhookStore {
	return &memWebhookStore{
		webhooks:   make(map[domain.WebhookID]domain.Webhook),
		deliveries: make(map[domain.WebhookDeliveryID]domain.WebhookDelivery),
	}
}

func (m *memWebhookStore) CreateWebhook(_ context.Context, wh domain.Webhook) (domain.Webhook, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if wh.ID.IsZero() {
		wh.ID = domain.NewWebhookID()
	}
	m.webhooks[wh.ID] = wh
	return wh, nil
}

func (m *memWebhookStore) GetWebhook(_ context.Context, id domain.WebhookID) (domain.Webhook, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	wh, ok := m.webhooks[id]
	if !ok {
		return domain.Webhook{}, domain.NotFound("webhook not found")
	}
	return wh, nil
}

func (m *memWebhookStore) ListWebhooks(_ context.Context) ([]domain.Webhook, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.Webhook, 0, len(m.webhooks))
	for _, wh := range m.webhooks {
		out = append(out, wh)
	}
	return out, nil
}

func (m *memWebhookStore) DeleteWebhook(_ context.Context, id domain.WebhookID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.webhooks, id)
	return nil
}

func (m *memWebhookStore) InsertWebhookDelivery(_ context.Context, d domain.WebhookDelivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.ID.IsZero() {
		d.ID = domain.NewWebhookDeliveryID()
	}
	m.deliveries[d.ID] = d
	m.order = append(m.order, d.ID)
	return nil
}

func (m *memWebhookStore) GetWebhookDelivery(_ context.Context, id domain.WebhookDeliveryID) (domain.WebhookDelivery, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.deliveries[id]
	if !ok {
		return domain.WebhookDelivery{}, domain.NotFound("delivery not found")
	}
	return d, nil
}

func (m *memWebhookStore) ListWebhookDeliveries(_ context.Context, webhookID domain.WebhookID, limit int) ([]domain.WebhookDelivery, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.WebhookDelivery
	for i := len(m.order) - 1; i >= 0; i-- {
		d := m.deliveries[m.order[i]]
		if d.WebhookID == webhookID {
			out = append(out, d)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func TestDispatcherHMACSigningWildcardAndFiltering(t *testing.T) {
	type receivedReq struct {
		event    string
		delivery string
		sig      string
		body     []byte
	}

	var mu sync.Mutex
	received := make(map[string][]receivedReq)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		received[r.URL.Path] = append(received[r.URL.Path], receivedReq{
			event:    r.Header.Get(HeaderEvent),
			delivery: r.Header.Get(HeaderDelivery),
			sig:      r.Header.Get(HeaderSignature),
			body:     body,
		})
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	store := newMemWebhookStore()
	ctx := context.Background()

	whWildcard, _ := store.CreateWebhook(ctx, domain.Webhook{
		Name:    "all-signed",
		URL:     srv.URL + "/all",
		Secret:  "top-secret-key",
		Events:  []string{"*"},
		Enabled: true,
	})
	whExact, _ := store.CreateWebhook(ctx, domain.Webhook{
		Name:    "upload-only",
		URL:     srv.URL + "/upload",
		Secret:  "",
		Events:  []string{"asset.upload"},
		Enabled: true,
	})
	_, _ = store.CreateWebhook(ctx, domain.Webhook{
		Name:    "disabled-hook",
		URL:     srv.URL + "/disabled",
		Secret:  "ignored",
		Events:  []string{"*"},
		Enabled: false,
	})
	_, _ = store.CreateWebhook(ctx, domain.Webhook{
		Name:    "non-matching",
		URL:     srv.URL + "/other",
		Events:  []string{"repository.delete"},
		Enabled: true,
	})

	bus := events.NewBus()
	disp := NewDispatcher(store, NewSafeHTTPClient(true))
	disp.Attach(bus)

	bus.Publish(ctx, spi.Event{
		Action:       "asset.upload",
		Actor:        "alice",
		ResourceType: "asset",
		ResourceID:   "repo/foo.jar",
		Outcome:      "success",
		Detail:       json.RawMessage(`{"size":42}`),
	})
	bus.Publish(ctx, spi.Event{
		Action:       "repository.create",
		Actor:        "admin",
		ResourceType: "repository",
		ResourceID:   "maven-releases",
		Outcome:      "success",
	})

	shutCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := disp.Shutdown(shutCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	if got := len(received["/all"]); got != 2 {
		t.Fatalf("expected wildcard webhook to receive 2 events, got %d", got)
	}
	for _, req := range received["/all"] {
		if req.delivery == "" {
			t.Fatal("missing X-Arka-Delivery header")
		}
		if !VerifySignature("top-secret-key", req.body, req.sig) {
			t.Fatalf("invalid HMAC signature %q for event %q", req.sig, req.event)
		}
		if VerifySignature("wrong-secret", req.body, req.sig) {
			t.Fatal("signature should not verify with wrong secret")
		}
	}

	if got := len(received["/upload"]); got != 1 {
		t.Fatalf("expected exact webhook to receive 1 event, got %d", got)
	}
	if received["/upload"][0].sig != "" {
		t.Fatalf("expected empty signature when webhook secret is empty, got %q", received["/upload"][0].sig)
	}
	if received["/upload"][0].event != "asset.upload" {
		t.Fatalf("unexpected event header: %q", received["/upload"][0].event)
	}
	if len(received["/disabled"]) != 0 {
		t.Fatalf("disabled webhook must not receive events, got %d", len(received["/disabled"]))
	}
	if len(received["/other"]) != 0 {
		t.Fatalf("non-matching webhook must not receive events, got %d", len(received["/other"]))
	}

	allDeliveries, err := store.ListWebhookDeliveries(ctx, whWildcard.ID, 10)
	if err != nil || len(allDeliveries) != 2 {
		t.Fatalf("expected 2 recorded deliveries for wildcard hook, got %d (err=%v)", len(allDeliveries), err)
	}
	for _, d := range allDeliveries {
		if !d.Success || d.StatusCode != http.StatusAccepted {
			t.Fatalf("unexpected delivery record: %+v", d)
		}
	}

	exactDeliveries, err := store.ListWebhookDeliveries(ctx, whExact.ID, 10)
	if err != nil || len(exactDeliveries) != 1 {
		t.Fatalf("expected 1 recorded delivery for exact hook, got %d (err=%v)", len(exactDeliveries), err)
	}
}

func TestDispatcherReplayDelivery(t *testing.T) {
	var calls atomic.Int32
	var lastSig atomic.Value
	var lastBody atomic.Value

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		lastSig.Store(r.Header.Get(HeaderSignature))
		lastBody.Store(string(body))
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	store := newMemWebhookStore()
	ctx := context.Background()
	wh, _ := store.CreateWebhook(ctx, domain.Webhook{
		Name:    "flaky-hook",
		URL:     srv.URL,
		Secret:  "replay-secret",
		Events:  []string{"asset.*"},
		Enabled: true,
	})

	bus := events.NewBus()
	disp := NewDispatcher(store, NewSafeHTTPClient(true))
	disp.Attach(bus)

	bus.Publish(ctx, spi.Event{
		Action:       "asset.delete",
		Actor:        "admin",
		ResourceType: "asset",
		ResourceID:   "a/b/c.tgz",
		Outcome:      "success",
	})

	// Wait for initial delivery via a separate shutdownable dispatcher instance,
	// then replay via a fresh dispatcher sharing the same store.
	if err := disp.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	deliveries, err := store.ListWebhookDeliveries(ctx, wh.ID, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatalf("expected 1 failed initial delivery, got %d (err=%v)", len(deliveries), err)
	}
	orig := deliveries[0]
	if orig.Success || orig.StatusCode != http.StatusInternalServerError {
		t.Fatalf("expected failed HTTP 500 delivery, got %+v", orig)
	}

	replayDisp := NewDispatcher(store, NewSafeHTTPClient(true))
	replayed, err := replayDisp.ReplayDelivery(ctx, orig.ID)
	if err != nil {
		t.Fatalf("replay delivery: %v", err)
	}
	if replayed.ID == orig.ID {
		t.Fatal("replayed delivery must have a new delivery ID")
	}
	if !replayed.Success || replayed.StatusCode != http.StatusOK {
		t.Fatalf("expected successful replay, got %+v", replayed)
	}
	if string(replayed.Payload) != string(orig.Payload) {
		t.Fatalf("replayed payload mismatch:\n got: %s\nwant: %s", replayed.Payload, orig.Payload)
	}
	if !VerifySignature("replay-secret", replayed.Payload, lastSig.Load().(string)) {
		t.Fatal("replayed delivery signature verification failed")
	}

	all, _ := store.ListWebhookDeliveries(ctx, wh.ID, 10)
	if len(all) != 2 {
		t.Fatalf("expected 2 total delivery records after replay, got %d", len(all))
	}
}

type pausedAttemptPersistence struct {
	*memWebhookStore
	entered, resume chan struct{}
}

func (s *pausedAttemptPersistence) InsertWebhookDelivery(ctx context.Context, d domain.WebhookDelivery) error {
	close(s.entered)
	select {
	case <-s.resume:
		return s.memWebhookStore.InsertWebhookDelivery(ctx, d)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestShutdownCancelsAndDrainsInFlightDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	store := &pausedAttemptPersistence{memWebhookStore: newMemWebhookStore(), entered: make(chan struct{}), resume: make(chan struct{})}
	hook, err := store.CreateWebhook(ctx, domain.Webhook{URL: server.URL, Enabled: true, Events: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher := NewDispatcher(store, NewSafeHTTPClient(true))
	dispatcher.dispatchEvent(ctx, spi.Event{Action: "asset.published"})
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	stopped, stop := context.WithCancel(ctx)
	stop()
	returned := make(chan error, 1)
	go func() { returned <- dispatcher.Shutdown(stopped) }()
	select {
	case <-store.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case err := <-returned:
		t.Fatalf("shutdown returned before the database attempt completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(store.resume)
	select {
	case err := <-returned:
		if err != context.Canceled {
			t.Fatalf("shutdown should report the caller cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	attempts, err := store.ListWebhookDeliveries(ctx, hook.ID, 10)
	if err != nil || len(attempts) != 1 || attempts[0].Success {
		t.Fatalf("expected the canceled attempt to be recorded: %+v, %v", attempts, err)
	}
}
