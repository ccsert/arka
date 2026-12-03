package webhooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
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
	store        spi.WebhookStore
	httpClient   *http.Client
	allowPrivate bool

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

func NewDispatcher(store spi.WebhookStore, allowPrivate bool) *Dispatcher {
	bgCtx, cancel := context.WithCancel(context.Background())
	persistenceCtx, cancelPersistence := context.WithCancel(context.Background())
	return &Dispatcher{
		store:             store,
		httpClient:        newSafeHTTPClient(allowPrivate),
		allowPrivate:      allowPrivate,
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
	if !wh.Enabled {
		return domain.WebhookDelivery{}, domain.InvalidState("webhook is disabled")
	}
	if orig.EventAction != "webhook.ping" {
		if !matchesTargetVersion(wh.TargetVersion, orig.TargetVersion) {
			return domain.WebhookDelivery{}, domain.InvalidState("webhook target URL changed since original delivery")
		}
		if err := validateSubscription(wh, orig.EventAction, orig.Payload); err != nil {
			return domain.WebhookDelivery{}, err
		}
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
	return ValidateURL(raw, d.allowPrivate)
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
			raw, err := json.Marshal(spi.WebhookJobPayload{
				EventID: ev.ID, WebhookID: wh.ID, EventAction: ev.Action, Payload: payload, TargetVersion: wh.TargetVersion,
			})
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
	if !matchesTargetVersion(wh.TargetVersion, input.TargetVersion) {
		return domain.WebhookDelivery{}, domain.InvalidState("webhook target URL changed since event was queued")
	}
	if err := validateSubscription(wh, input.EventAction, input.Payload); err != nil {
		return domain.WebhookDelivery{}, err
	}
	delivery, err := d.deliver(ctx, wh, input.EventAction, input.EventID, input.Payload)
	if err == nil && !delivery.Success {
		return delivery, fmt.Errorf("webhook delivery failed (HTTP status %d)", delivery.StatusCode)
	}
	return delivery, err
}

func matchesTargetVersion(current, expected int64) bool {
	if expected <= 0 {
		return current <= 1
	}
	return current == expected
}

func (d *Dispatcher) deliver(ctx context.Context, wh domain.Webhook, eventAction string, eventID spi.WebhookEventID, payload []byte) (domain.WebhookDelivery, error) {
	deliveryID := domain.NewWebhookDeliveryID()
	start := time.Now()

	delivery := domain.WebhookDelivery{
		ID:            deliveryID,
		WebhookID:     wh.ID,
		EventAction:   eventAction,
		Payload:       append(json.RawMessage(nil), payload...),
		TargetVersion: wh.TargetVersion,
		CreatedAt:     time.Now().UTC(),
	}

	d.send(ctx, wh, eventID, &delivery)
	delivery.DurationMs = time.Since(start).Milliseconds()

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

func (d *Dispatcher) send(ctx context.Context, wh domain.Webhook, eventID spi.WebhookEventID, delivery *domain.WebhookDelivery) {
	if err := validateDestination(wh.URL, d.allowPrivate); err != nil {
		delivery.ErrorMessage = domain.WebhookErrorInvalidURL
		if errors.Is(err, errWebhookNetworkPolicy) {
			delivery.ErrorMessage = domain.WebhookErrorNetworkPolicy
		}
		return
	}
	if err := ValidateHeaders(wh.Headers); err != nil {
		delivery.ErrorMessage = domain.WebhookErrorInvalidHeaders
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(delivery.Payload))
	if err != nil {
		delivery.ErrorMessage = domain.WebhookErrorInvalidURL
		return
	}
	for key, value := range wh.Headers {
		req.Header.Set(key, value)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Arka-Webhook/1.0")
	req.Header.Set(HeaderEvent, delivery.EventAction)
	req.Header.Set(HeaderDelivery, delivery.ID.String())
	req.Header.Set(HeaderEventID, eventID.String())
	req.Header.Set(HeaderAttemptID, delivery.ID.String())
	if wh.Secret != "" {
		req.Header.Set(HeaderSignature, SignPayload(wh.Secret, delivery.Payload))
	}

	resp, err := d.httpClient.Do(req)
	if err != nil {
		delivery.ErrorMessage = classifyRequestError(err)
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	delivery.StatusCode = resp.StatusCode
	delivery.Success = resp.StatusCode >= 200 && resp.StatusCode < 300
	delivery.ErrorMessage = delivery.SafeErrorMessage()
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
