package core

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// persistAuditedEvent records the audit and durable webhook jobs in the current
// write transaction. Subscribers see the event only after a successful commit.
func (k *Kernel) persistAuditedEvent(ctx context.Context, ev spi.Event, auditAction string, detail any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return domain.Internal("encode audit detail", err)
	}
	ev.Detail, ev.RequestID, ev.OccurredAt = raw, auth.RequestIDFrom(ctx), time.Now().UTC()
	ev.AuditPersisted = true
	if err := k.store.InsertAuditEvent(ctx, domain.AuditEvent{
		Actor: ev.Actor, Action: auditAction, ResourceType: ev.ResourceType, ResourceID: ev.ResourceID,
		Outcome: ev.Outcome, RequestID: ev.RequestID, Detail: ev.Detail, CreatedAt: ev.OccurredAt,
	}); err != nil {
		return err
	}
	auth.MarkRequestAudited(ctx)
	if err := k.enqueuePublicationWebhook(ctx, &ev); err != nil {
		return err
	}
	if k.events != nil {
		afterPublication(ctx, true, func(ctx context.Context) { k.events.Publish(ctx, ev) })
	}
	return nil
}

func (k *Kernel) enqueuePublicationWebhook(ctx context.Context, ev *spi.Event) error {
	if outbox, ok := k.store.(spi.PublicationOutbox); ok {
		if ev.ID.IsZero() {
			ev.ID = spi.NewWebhookEventID()
		}
		if err := outbox.EnqueuePublicationEvent(ctx, *ev); err != nil {
			return err
		}
		ev.WebhookPersisted = true
	}
	return nil
}
