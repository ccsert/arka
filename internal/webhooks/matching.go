package webhooks

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func matchesWebhook(wh domain.Webhook, ev spi.Event) bool {
	return wh.Enabled && matchesEvent(wh.Events, ev.Action) &&
		matchesRepositoryScope(wh.RepositoryIDs, ev) && matchesFormatScope(wh.Formats, ev)
}

func matchesRepositoryScope(scope []domain.RepoID, ev spi.Event) bool {
	return len(scope) == 0 || slices.ContainsFunc(scope, func(id domain.RepoID) bool {
		return !id.IsZero() && (id == ev.RepositoryID || slices.Contains(ev.RepositoryIDs, id))
	})
}

func matchesFormatScope(scope []string, ev spi.Event) bool {
	return len(scope) == 0 || slices.ContainsFunc(scope, func(format string) bool {
		return format == strings.ToLower(ev.Format) || slices.ContainsFunc(ev.Formats, func(candidate string) bool {
			return format == strings.ToLower(candidate)
		})
	})
}

// validateSubscription re-evaluates persisted events against the subscription
// that is about to receive them. Older payloads can omit scope metadata.
func validateSubscription(wh domain.Webhook, action string, raw json.RawMessage) error {
	if !wh.Enabled {
		return domain.InvalidState("webhook is disabled")
	}
	if !matchesEvent(wh.Events, action) {
		return domain.InvalidState("webhook no longer subscribes to this event")
	}
	if len(wh.RepositoryIDs) == 0 && len(wh.Formats) == 0 {
		return nil
	}
	var payload spi.WebhookEventPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return domain.InvalidState("cannot verify webhook event scope")
	}
	ev := spi.Event{Format: payload.Format, Formats: payload.Formats}
	ev.RepositoryID = parseEventRepositoryID(payload.RepositoryID)
	for _, value := range payload.RepositoryIDs {
		if id := parseEventRepositoryID(value); !id.IsZero() {
			ev.RepositoryIDs = append(ev.RepositoryIDs, id)
		}
	}
	if !matchesRepositoryScope(wh.RepositoryIDs, ev) || !matchesFormatScope(wh.Formats, ev) {
		return domain.InvalidState("webhook no longer subscribes to this event scope")
	}
	return nil
}

func parseEventRepositoryID(value string) domain.RepoID {
	id, err := domain.ParseRepoID(value)
	if err != nil || !strings.EqualFold(id.String(), value) {
		return domain.RepoID{}
	}
	return id
}
