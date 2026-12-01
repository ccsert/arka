package postgres

import (
	"context"
	"encoding/json"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/jackc/pgx/v5"
)

var _ spi.WebhookOutbox = (*Store)(nil)

func (s *Store) RecordsPublicationWebhooks() bool { return true }

func (s *Store) EnqueueWebhookEvent(ctx context.Context, id spi.WebhookEventID, action, actor string, payload json.RawMessage) error {
	if _, err := s.pool.Exec(ctx, "SELECT arka_enqueue_webhook_event($1,$2,$3,$4::jsonb)", id, action, actor, ensureJSON(payload)); err != nil {
		return domain.Internal("enqueue webhook event", err)
	}
	return nil
}

func setPublicationEventMetadata(ctx context.Context, tx pgx.Tx) error {
	meta := spi.GetPublicationEventMetadata(ctx)
	if meta.Actor == "" && meta.RequestID == "" {
		return nil
	}
	_, err := tx.Exec(ctx, "SELECT set_config('arka.event_actor',$1,true), set_config('arka.event_request_id',$2,true)", meta.Actor, meta.RequestID)
	return err
}

func (s *Store) RecordWebhookAttempt(ctx context.Context, d domain.WebhookDelivery, eventID spi.WebhookEventID) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO webhook_deliveries (id, webhook_id, event_action, payload, status_code, success, error_message, duration_ms, created_at, event_id)
		VALUES ($1,$2,$3,$4::jsonb,$5,$6,$7,$8,$9,$10)`,
		d.ID, d.WebhookID, d.EventAction, ensureJSON(d.Payload), d.StatusCode, d.Success, d.ErrorMessage, d.DurationMs, d.CreatedAt, eventID)
	if err != nil {
		return domain.Internal("record webhook attempt", err)
	}
	return nil
}

func (s *Store) WebhookAttemptEventID(ctx context.Context, id domain.WebhookDeliveryID) (eventID spi.WebhookEventID, err error) {
	err = s.pool.QueryRow(ctx, "SELECT coalesce(event_id,id) FROM webhook_deliveries WHERE id=$1", id).Scan(&eventID)
	return
}
