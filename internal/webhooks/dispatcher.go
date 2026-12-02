package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	HeaderEvent     = "X-Arka-Event"
	HeaderEventID   = "X-Arka-Event-Id"
	HeaderAttemptID = "X-Arka-Attempt-Id"
	HeaderDelivery  = "X-Arka-Delivery"
	HeaderSignature = "X-Arka-Signature-256"
)

type EventPayload = spi.WebhookEventPayload

const attemptPersistenceTimeout = 5 * time.Second

// Dispatcher subscribes to domain EventBus notifications, signs and delivers
// webhook HTTP POST requests with tracked concurrency, and records every attempt.
type Dispatcher struct {
	store      spi.WebhookStore
	httpClient *http.Client

	mu                sync.RWMutex
	closed            bool
	enqueuer          spi.AsyncJobEnqueuer
	drained           chan struct{}
	active            int
	wg                sync.WaitGroup
	bgCtx             context.Context
	cancel            context.CancelFunc
	persistenceCtx    context.Context
	cancelPersistence context.CancelFunc
	persistenceClosed bool
	persistence       sync.WaitGroup
}

func NewDispatcher(store spi.WebhookStore, httpClient *http.Client) *Dispatcher {
	if httpClient == nil {
		httpClient = NewSafeHTTPClient(false)
	} else {
		// Keep the caller's transport, timeout and cookie jar while enforcing the
		// same redirect policy for every dispatcher.
		client := *httpClient
		client.CheckRedirect = stopWebhookRedirect
		httpClient = &client
	}
	bgCtx, cancel := context.WithCancel(context.Background())
	persistenceCtx, cancelPersistence := context.WithCancel(context.Background())
	return &Dispatcher{
		store:             store,
		httpClient:        httpClient,
		bgCtx:             bgCtx,
		drained:           make(chan struct{}),
		cancel:            cancel,
		persistenceCtx:    persistenceCtx,
		cancelPersistence: cancelPersistence,
	}
}

// Attach subscribes the dispatcher to the domain EventBus.
func (d *Dispatcher) Attach(bus spi.EventBus) {
	if bus == nil {
		return
	}
	bus.Subscribe(func(ctx context.Context, ev spi.Event) {
		d.dispatchEvent(ctx, ev)
	})
}

// Shutdown reserves the last part of the caller's budget for database writes
// after canceling HTTP. It joins admitted writes before returning.
func (d *Dispatcher) Shutdown(ctx context.Context) error {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		if d.active == 0 {
			close(d.drained)
		}
	}
	d.mu.Unlock()
	defer d.cancel()
	defer d.stopPersistence()

	deliveryCtx := ctx
	deadline, bounded := ctx.Deadline()
	if bounded {
		reserve := min(attemptPersistenceTimeout, max(0, time.Until(deadline)/2))
		var cancel context.CancelFunc
		deliveryCtx, cancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer cancel()
	}
	select {
	case <-d.drained:
		d.wg.Wait()
		return nil
	case <-deliveryCtx.Done():
		d.cancel()
	}

	drainUntil := time.Now().Add(attemptPersistenceTimeout)
	if bounded && deadline.Before(drainUntil) {
		drainUntil = deadline
	}
	cleanup, cancel := context.WithDeadline(context.WithoutCancel(ctx), drainUntil)
	defer cancel()
	select {
	case <-d.drained:
		d.wg.Wait()
		return ctx.Err()
	case <-cleanup.Done():
		return fmt.Errorf("drain webhook persistence: %w", cleanup.Err())
	}
}

func (d *Dispatcher) stopPersistence() {
	d.mu.Lock()
	d.persistenceClosed = true
	d.mu.Unlock()
	d.cancelPersistence()
	d.persistence.Wait()
}

func (d *Dispatcher) startDelivery(ctx context.Context) (context.Context, func(), error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, nil, domain.InvalidState("webhook dispatcher is shutting down")
	}
	d.active++
	d.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(d.bgCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
		d.finishDispatch()
	}, nil
}

func (d *Dispatcher) persistenceContext(ctx context.Context) (context.Context, func(), error) {
	d.mu.Lock()
	if d.persistenceClosed {
		d.mu.Unlock()
		return nil, nil, context.Canceled
	}
	d.persistence.Add(1)
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attemptPersistenceTimeout)
	stop := context.AfterFunc(d.persistenceCtx, cancel)
	if d.persistenceCtx.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
		d.persistence.Done()
	}, nil
}

func (d *Dispatcher) finishDispatch() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.active--
	if d.closed && d.active == 0 {
		close(d.drained)
	}
}

// SignPayload returns the canonical X-Arka-Signature-256 header value ("sha256=<hex>").
func SignPayload(secret string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifySignature validates an X-Arka-Signature-256 header value in constant time.
func VerifySignature(secret string, payload []byte, signatureHeader string) bool {
	expected := SignPayload(secret, payload)
	return hmac.Equal([]byte(expected), []byte(strings.TrimSpace(signatureHeader)))
}

// ReplayDelivery re-sends a previously recorded webhook delivery synchronously
// and persists the new delivery attempt.
func (d *Dispatcher) ReplayDelivery(ctx context.Context, deliveryID domain.WebhookDeliveryID) (domain.WebhookDelivery, error) {
	ctx, finish, err := d.startDelivery(ctx)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	defer finish()
	orig, err := d.store.GetWebhookDelivery(ctx, deliveryID)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	wh, err := d.store.GetWebhook(ctx, orig.WebhookID)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	eventID := spi.WebhookEventID{UUID: orig.ID.UUID}
	if store, ok := d.store.(attemptStore); ok {
		eventID, err = store.WebhookAttemptEventID(ctx, orig.ID)
		if err != nil {
			return domain.WebhookDelivery{}, err
		}
	}
	return d.deliver(ctx, wh, orig.EventAction, eventID, orig.Payload)
}

func (d *Dispatcher) ValidateURL(raw string) error {
	transport, _ := d.httpClient.Transport.(*safeTransport)
	return ValidateURL(raw, transport != nil && transport.allowPrivate)
}

func (d *Dispatcher) TestWebhook(ctx context.Context, id domain.WebhookID, actor string) (domain.WebhookDelivery, error) {
	ctx, finish, err := d.startDelivery(ctx)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	defer finish()
	wh, err := d.store.GetWebhook(ctx, id)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	detail, _ := json.Marshal(struct {
		WebhookName string `json:"webhookName"`
		Test        bool   `json:"test"`
	}{wh.Name, true})
	ev := spi.Event{
		ID: spi.NewWebhookEventID(), Action: "webhook.ping", Actor: actor, Outcome: "success",
		ResourceType: "webhook", ResourceID: id.String(), Detail: detail,
	}
	payload, err := spi.MarshalWebhookEvent(ev)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	return d.deliver(ctx, wh, ev.Action, ev.ID, payload)
}

type attemptStore interface {
	RecordWebhookAttempt(context.Context, domain.WebhookDelivery, spi.WebhookEventID) error
	WebhookAttemptEventID(context.Context, domain.WebhookDeliveryID) (spi.WebhookEventID, error)
}

func (d *Dispatcher) SetEnqueuer(enqueuer spi.AsyncJobEnqueuer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enqueuer = enqueuer
}

func (d *Dispatcher) dispatchEvent(ctx context.Context, ev spi.Event) {
	if ev.WebhookPersisted && !ev.ID.IsZero() {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	enqueuer := d.enqueuer
	d.active++
	d.mu.Unlock()

	if ev.ID.IsZero() {
		ev.ID = spi.NewWebhookEventID()
	}
	if enqueuer != nil {
		defer d.finishDispatch()
		ctx, finish, err := d.persistenceContext(ctx)
		if err != nil {
			return
		}
		defer finish()
		if outbox, ok := enqueuer.(spi.WebhookOutbox); ok {
			payload, err := spi.MarshalWebhookEvent(ev)
			if err == nil {
				err = outbox.EnqueueWebhookEvent(ctx, ev.ID, ev.Action, ev.Actor, payload)
			}
			if err != nil {
				slog.Error("enqueue webhook event", "action", ev.Action, "error", err)
			}
			return
		}
		d.dispatchMatching(ctx, ev, func(wh domain.Webhook, payload []byte) {
			raw, err := json.Marshal(spi.WebhookJobPayload{EventID: ev.ID, WebhookID: wh.ID, EventAction: ev.Action, Payload: payload})
			if err == nil {
				_, err = enqueuer.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindWebhookDelivery, Payload: raw, CreatedBy: ev.Actor})
			}
			if err != nil {
				slog.Error("enqueue webhook delivery", "webhookId", wh.ID, "action", ev.Action)
			}
		})
		return
	}

	d.wg.Go(func() {
		defer d.finishDispatch()
		ctx, cancel := context.WithTimeout(d.bgCtx, 30*time.Second)
		defer cancel()
		var attempts sync.WaitGroup
		d.dispatchMatching(ctx, ev, func(wh domain.Webhook, payload []byte) {
			attempts.Go(func() {
				delCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				_, _ = d.deliver(delCtx, wh, ev.Action, ev.ID, payload)
			})
		})
		attempts.Wait()
	})
}

func (d *Dispatcher) dispatchMatching(ctx context.Context, ev spi.Event, send func(domain.Webhook, []byte)) {
	var hooks []domain.Webhook
	var err error
	if enabled, ok := d.store.(interface {
		ListEnabledWebhooks(context.Context) ([]domain.Webhook, error)
	}); ok {
		hooks, err = enabled.ListEnabledWebhooks(ctx)
	} else {
		hooks, err = d.store.ListWebhooks(ctx)
	}
	if err != nil {
		slog.Error("list webhooks for event", "action", ev.Action)
		return
	}
	payload, err := spi.MarshalWebhookEvent(ev)
	if err != nil {
		slog.Error("encode webhook event", "action", ev.Action)
		return
	}
	for _, wh := range hooks {
		if matchesWebhook(wh, ev) {
			send(wh, payload)
		}
	}
}

func (d *Dispatcher) DeliverQueued(ctx context.Context, input spi.WebhookJobPayload) (domain.WebhookDelivery, error) {
	ctx, finish, err := d.startDelivery(ctx)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	defer finish()
	wh, err := d.store.GetWebhook(ctx, input.WebhookID)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	if !wh.Enabled {
		return domain.WebhookDelivery{}, domain.InvalidState("webhook is disabled")
	}
	// A queued event can predate a scope change. Recheck scoped webhooks using
	// the original event metadata before sending the payload to the current URL.
	if len(wh.RepositoryIDs) != 0 || len(wh.Formats) != 0 {
		var payload spi.WebhookEventPayload
		if err := json.Unmarshal(input.Payload, &payload); err != nil {
			return domain.WebhookDelivery{}, domain.InvalidInput("invalid queued webhook event payload")
		}
		ev := spi.Event{RepositoryID: payload.RepositoryID, RepositoryIDs: payload.RepositoryIDs, Format: payload.Format, Formats: payload.Formats}
		if !matchesRepositoryScope(wh.RepositoryIDs, ev) || !matchesFormatScope(wh.Formats, ev) {
			return domain.WebhookDelivery{}, domain.InvalidState("queued event no longer matches the webhook scope")
		}
	}
	delivery, err := d.deliver(ctx, wh, input.EventAction, input.EventID, input.Payload)
	if err == nil && !delivery.Success {
		return delivery, fmt.Errorf("webhook delivery failed (HTTP status %d)", delivery.StatusCode)
	}
	return delivery, err
}

func (d *Dispatcher) deliver(ctx context.Context, wh domain.Webhook, eventAction string, eventID spi.WebhookEventID, payload []byte) (domain.WebhookDelivery, error) {
	deliveryID := domain.NewWebhookDeliveryID()
	start := time.Now()

	delivery := domain.WebhookDelivery{
		ID:          deliveryID,
		WebhookID:   wh.ID,
		EventAction: eventAction,
		Payload:     append(json.RawMessage(nil), payload...),
		CreatedAt:   time.Now().UTC(),
	}

	var req *http.Request
	err := d.ValidateURL(wh.URL)
	if err == nil {
		err = ValidateHeaders(wh.Headers)
	}
	if err == nil {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(payload))
	}
	if err != nil {
		delivery.Success = false
		delivery.ErrorMessage = fmt.Sprintf("build request: %v", err)
		delivery.DurationMs = time.Since(start).Milliseconds()
	} else {
		for key, value := range wh.Headers {
			req.Header.Set(key, value)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Arka-Webhook/1.0")
		req.Header.Set(HeaderEvent, eventAction)
		req.Header.Set(HeaderDelivery, deliveryID.String())
		req.Header.Set(HeaderEventID, eventID.String())
		req.Header.Set(HeaderAttemptID, deliveryID.String())
		if wh.Secret != "" {
			req.Header.Set(HeaderSignature, SignPayload(wh.Secret, payload))
		}

		resp, doErr := d.httpClient.Do(req)
		delivery.DurationMs = time.Since(start).Milliseconds()
		if doErr != nil {
			delivery.Success = false
			delivery.ErrorMessage = "webhook request failed"
			if requestErr, ok := doErr.(*url.Error); ok {
				delivery.ErrorMessage = requestErr.Err.Error()
			}
		} else {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			delivery.StatusCode = resp.StatusCode
			delivery.Success = resp.StatusCode >= 200 && resp.StatusCode < 300
			if !delivery.Success {
				delivery.ErrorMessage = fmt.Sprintf("webhook endpoint returned HTTP %d", resp.StatusCode)
			}
		}
	}

	saveCtx, finish, err := d.persistenceContext(ctx)
	if err != nil {
		return delivery, err
	}
	defer finish()
	if store, ok := d.store.(attemptStore); ok {
		return delivery, store.RecordWebhookAttempt(saveCtx, delivery, eventID)
	}
	return delivery, d.store.InsertWebhookDelivery(saveCtx, delivery)
}

func matchesEvent(patterns []string, action string) bool {
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if p == "*" || p == action {
			return true
		}
		if strings.HasSuffix(p, ".*") {
			prefix := strings.TrimSuffix(p, "*")
			if strings.HasPrefix(action, prefix) {
				return true
			}
		}
	}
	return false
}
