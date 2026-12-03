package spi

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/google/uuid"
)

type WebhookEventID struct{ uuid.UUID }

func NewWebhookEventID() WebhookEventID { return WebhookEventID{uuid.New()} }
func (id WebhookEventID) IsZero() bool  { return id.UUID == uuid.Nil }

// WebhookOutbox persists matched deliveries as durable jobs.
type WebhookOutbox interface {
	EnqueueWebhookEvent(context.Context, WebhookEventID, string, string, json.RawMessage) error
}

// PublicationOutbox enqueues an event through the active publication transaction.
type PublicationOutbox interface {
	EnqueuePublicationEvent(context.Context, Event) error
}

// WithRepository adds the repository scope to an event.
func (ev Event) WithRepository(repo domain.Repository) Event {
	ev.RepositoryID = repo.ID
	ev.RepositoryName, ev.Format = repo.Name, repo.Format
	return ev
}

type WebhookEventPayload struct {
	RepositoryID   string          `json:"repositoryId,omitempty"`
	RepositoryName string          `json:"repositoryName,omitempty"`
	Format         string          `json:"format,omitempty"`
	RepositoryIDs  []string        `json:"repositoryIds,omitempty"`
	Formats        []string        `json:"formats,omitempty"`
	Action         string          `json:"action"`
	Actor          string          `json:"actor"`
	ResourceType   string          `json:"resourceType"`
	ResourceID     string          `json:"resourceId"`
	Outcome        string          `json:"outcome"`
	RequestID      string          `json:"requestId,omitempty"`
	Detail         json.RawMessage `json:"detail,omitempty"`
	OccurredAt     time.Time       `json:"occurredAt"`
}

func MarshalWebhookEvent(ev Event) ([]byte, error) {
	occurred := ev.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}
	var repoID string
	if !ev.RepositoryID.IsZero() {
		repoID = ev.RepositoryID.String()
	}
	var repoIDs []string
	for _, id := range ev.RepositoryIDs {
		if !id.IsZero() {
			repoIDs = append(repoIDs, id.String())
		}
	}
	return json.Marshal(WebhookEventPayload{
		Action: ev.Action, Actor: ev.Actor, ResourceType: ev.ResourceType,
		ResourceID: ev.ResourceID, Outcome: ev.Outcome, RequestID: ev.RequestID,
		Detail: ev.Detail, OccurredAt: occurred,
		RepositoryID: repoID, RepositoryName: ev.RepositoryName, Format: ev.Format,
		RepositoryIDs: repoIDs, Formats: ev.Formats,
	})
}
