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

	mu     sync.RWMutex
	closed bool
	wg     sync.WaitGroup
	bgCtx  context.Context
	cancel context.CancelFunc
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
	bus.Subscribe(func(_ context.Context, ev spi.Event) {
		d.dispatchEvent(ev)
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

func (d *Dispatcher) dispatchEvent(ev spi.Event) {
	d.mu.RLock()
	if d.closed {
		d.mu.RUnlock()
		return
	}
	d.wg.Add(1)
	d.mu.RUnlock()

	go func() {
		defer d.wg.Done()

		ctx, cancel := context.WithTimeout(d.bgCtx, 30*time.Second)
		defer cancel()

		hooks, err := d.store.ListWebhooks(ctx)
		if err != nil || len(hooks) == 0 {
			return
		}
		payload, err := marshalEventPayload(ev)
		if err != nil {
			return
		}

		for _, wh := range hooks {
			if !wh.Enabled || !matchesEvent(wh.Events, ev.Action) {
				continue
			}
			// Parent goroutine holds >= 1 WaitGroup count, so Add(1) is race-free with Wait().
			d.wg.Add(1)
			go func(hook domain.Webhook) {
				defer d.wg.Done()
				delCtx, delCancel := context.WithTimeout(d.bgCtx, 15*time.Second)
				defer delCancel()
				_, _ = d.deliver(delCtx, hook, ev.Action, payload)
			}(wh)
		}
	}()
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
