package postgres

import (
	"context"
	"encoding/json"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5/pgconn"
)

var _ spi.WebhookOutbox = (*Store)(nil)

var _ spi.PublicationOutbox = (*Store)(nil)

func (s *Store) EnqueueWebhookEvent(ctx context.Context, id spi.WebhookEventID, action, actor string, payload json.RawMessage) error {
	return enqueueWebhookEvent(ctx, s.pool, id, action, actor, payload)
}

type webhookEventWriter interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func enqueueWebhookEvent(ctx context.Context, db webhookEventWriter, id spi.WebhookEventID, action, actor string, payload json.RawMessage) error {
	if _, err := db.Exec(ctx, "SELECT arka_enqueue_webhook_event($1,$2,$3,$4::jsonb)", id, action, actor, ensureJSON(payload)); err != nil {
		return domain.Internal("enqueue webhook event", err)
	}
	return nil
}

func (s *Store) EnqueuePublicationEvent(ctx context.Context, ev spi.Event) error {
	p, ok := ctx.Value(publicationKey{}).(publication)
	if !ok || p.store != s || ev.ID.IsZero() {
		return domain.InvalidState("publication event requires an active transaction and event ID")
	}
	payload, err := spi.MarshalWebhookEvent(ev)
	if err != nil {
		return err
	}
	return enqueueWebhookEvent(ctx, p.tx, ev.ID, ev.Action, ev.Actor, payload)
}

func (s *Store) RecordWebhookAttempt(ctx context.Context, d domain.WebhookDelivery, eventID spi.WebhookEventID) error {
	targetVersion := d.TargetVersion
	if targetVersion <= 0 {
		targetVersion = 1
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, target_version, created_at, event_id)
		VALUES ($1,$2,$3,$4::jsonb,$5,$6,$7,$8,$9,$10,$11)`,
		d.ID, d.WebhookID, d.EventAction, ensureJSON(d.Payload), d.StatusCode, d.Success, d.SafeErrorMessage(), d.DurationMs, targetVersion, d.CreatedAt, eventID)
	if err != nil {
		return domain.Internal("record webhook attempt", err)
	}
	return nil
}

func (s *Store) WebhookAttemptEventID(ctx context.Context, id domain.WebhookDeliveryID) (eventID spi.WebhookEventID, err error) {
	err = s.pool.QueryRow(ctx, "SELECT coalesce(event_id,id) FROM webhook_deliveries WHERE id=$1", id).Scan(&eventID)
	return
}
