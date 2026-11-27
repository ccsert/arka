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
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	HeaderEvent     = "X-Arka-Event"
	HeaderDelivery  = "X-Arka-Delivery"
	HeaderSignature = "X-Arka-Signature-256"
)

// EventPayload is the typed JSON body delivered to webhook endpoints.
type EventPayload struct {
	Action       string          `json:"action"`
	Actor        string          `json:"actor"`
	ResourceType string          `json:"resourceType"`
	ResourceID   string          `json:"resourceId"`
	Outcome      string          `json:"outcome"`
	RequestID    string          `json:"requestId,omitempty"`
	Detail       json.RawMessage `json:"detail,omitempty"`
	OccurredAt   time.Time       `json:"occurredAt"`
}

// Dispatcher subscribes to domain EventBus notifications, signs and delivers
// webhook HTTP POST requests with tracked concurrency, and records every attempt.
type Dispatcher struct {
	store      spi.WebhookStore
	httpClient *http.Client

	mu       sync.RWMutex
	closed   bool
	enqueuer spi.AsyncJobEnqueuer
	wg       sync.WaitGroup
	bgCtx    context.Context
	cancel   context.CancelFunc
}

func NewDispatcher(store spi.WebhookStore, httpClient *http.Client) *Dispatcher {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	bgCtx, cancel := context.WithCancel(context.Background())
	return &Dispatcher{
		store:      store,
		httpClient: httpClient,
		bgCtx:      bgCtx,
		cancel:     cancel,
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

// Shutdown stops accepting new webhook deliveries and waits for in-flight
// deliveries to finish until ctx expires.
func (d *Dispatcher) Shutdown(ctx context.Context) error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()

	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		d.cancel()
		return nil
	case <-ctx.Done():
		d.cancel()
		return ctx.Err()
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
	orig, err := d.store.GetWebhookDelivery(ctx, deliveryID)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	wh, err := d.store.GetWebhook(ctx, orig.WebhookID)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	return d.deliver(ctx, wh, orig.EventAction, orig.Payload)
}

func (d *Dispatcher) SetEnqueuer(enqueuer spi.AsyncJobEnqueuer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.enqueuer = enqueuer
}

func (d *Dispatcher) dispatchEvent(ctx context.Context, ev spi.Event) {
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return
	}
	enqueuer := d.enqueuer
	d.wg.Add(1)
	d.mu.RUnlock()

	if enqueuer != nil {
		defer d.wg.Done()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var deliveries []json.RawMessage
		batch, canBatch := enqueuer.(interface {
			EnqueueWebhookDeliveries(context.Context, string, []json.RawMessage) error
		})
		d.dispatchMatching(ctx, ev, func(wh domain.Webhook, payload []byte) {
			raw, err := json.Marshal(spi.WebhookJobPayload{WebhookID: wh.ID, EventAction: ev.Action, Payload: payload})
			if err == nil && canBatch {
				deliveries = append(deliveries, raw)
				return
			}
			if err == nil {
				_, err = enqueuer.EnqueueAsyncJob(ctx, domain.AsyncJob{Kind: domain.JobKindWebhookDelivery, Payload: raw, CreatedBy: ev.Actor})
			}
			if err != nil {
				slog.Error("enqueue webhook delivery", "webhookId", wh.ID, "action", ev.Action)
			}
		})
		if len(deliveries) > 0 {
			if err := batch.EnqueueWebhookDeliveries(ctx, ev.Actor, deliveries); err != nil {
				slog.Error("enqueue webhook deliveries", "action", ev.Action, "error", err)
			}
		}
		return
	}

	go func() {
		defer d.wg.Done()
		ctx, cancel := context.WithTimeout(d.bgCtx, 30*time.Second)
		defer cancel()
		d.dispatchMatching(ctx, ev, func(wh domain.Webhook, payload []byte) {
			d.wg.Go(func() {
				delCtx, cancel := context.WithTimeout(d.bgCtx, 15*time.Second)
				defer cancel()
				_, _ = d.deliver(delCtx, wh, ev.Action, payload)
			})
		})
	}()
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
	payload, err := marshalEventPayload(ev)
	if err != nil {
		slog.Error("encode webhook event", "action", ev.Action)
		return
	}
	for _, wh := range hooks {
		if wh.Enabled && matchesEvent(wh.Events, ev.Action) {
			send(wh, payload)
		}
	}
}

func (d *Dispatcher) DeliverQueued(ctx context.Context, id domain.WebhookID, action string, payload json.RawMessage) (domain.WebhookDelivery, error) {
	wh, err := d.store.GetWebhook(ctx, id)
	if err != nil {
		return domain.WebhookDelivery{}, err
	}
	if !wh.Enabled {
		return domain.WebhookDelivery{}, domain.InvalidState("webhook is disabled")
	}
	delivery, err := d.deliver(ctx, wh, action, payload)
	if err == nil && !delivery.Success {
		return delivery, fmt.Errorf("webhook delivery failed (HTTP status %d)", delivery.StatusCode)
	}
	return delivery, err
}

func (d *Dispatcher) deliver(ctx context.Context, wh domain.Webhook, eventAction string, payload []byte) (domain.WebhookDelivery, error) {
	deliveryID := domain.NewWebhookDeliveryID()
	start := time.Now()

	delivery := domain.WebhookDelivery{
		ID:          deliveryID,
		WebhookID:   wh.ID,
		EventAction: eventAction,
		Payload:     append(json.RawMessage(nil), payload...),
		CreatedAt:   time.Now().UTC(),
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wh.URL, bytes.NewReader(payload))
	if err != nil {
		delivery.Success = false
		delivery.ErrorMessage = fmt.Sprintf("build request: %v", err)
		delivery.DurationMs = time.Since(start).Milliseconds()
	} else {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Arka-Webhook/1.0")
		req.Header.Set(HeaderEvent, eventAction)
		req.Header.Set(HeaderDelivery, deliveryID.String())
		if wh.Secret != "" {
			req.Header.Set(HeaderSignature, SignPayload(wh.Secret, payload))
		}

		resp, doErr := d.httpClient.Do(req)
		delivery.DurationMs = time.Since(start).Milliseconds()
		if doErr != nil {
			delivery.Success = false
			delivery.ErrorMessage = doErr.Error()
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

	saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer saveCancel()
	if err := d.store.InsertWebhookDelivery(saveCtx, delivery); err != nil {
		return delivery, err
	}
	return delivery, nil
}

func marshalEventPayload(ev spi.Event) ([]byte, error) {
	occurred := ev.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	return json.Marshal(EventPayload{
		Action:       ev.Action,
		Actor:        ev.Actor,
		ResourceType: ev.ResourceType,
		ResourceID:   ev.ResourceID,
		Outcome:      ev.Outcome,
		RequestID:    ev.RequestID,
		Detail:       ev.Detail,
		OccurredAt:   occurred,
	})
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
