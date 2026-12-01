package spi

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
)

type WebhookEventID struct{ uuid.UUID }

func NewWebhookEventID() WebhookEventID { return WebhookEventID{uuid.New()} }
func (id WebhookEventID) IsZero() bool  { return id.UUID == uuid.Nil }

// WebhookOutbox persists matched deliveries as durable jobs. Publications
// recorded by the store are already queued when the event bus is notified.
type WebhookOutbox interface {
	EnqueueWebhookEvent(context.Context, WebhookEventID, string, string, json.RawMessage) error
	RecordsPublicationWebhooks() bool
}

type publicationEventMetadataKey struct{}

type PublicationEventMetadata struct {
	Actor, RequestID string
}

func WithPublicationEventMetadata(ctx context.Context, actor, requestID string) context.Context {
	return context.WithValue(ctx, publicationEventMetadataKey{}, PublicationEventMetadata{actor, requestID})
}

func GetPublicationEventMetadata(ctx context.Context) PublicationEventMetadata {
	metadata, _ := ctx.Value(publicationEventMetadataKey{}).(PublicationEventMetadata)
	return metadata
}
