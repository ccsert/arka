package spi

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestMarshalWebhookEventRepositoryScope(t *testing.T) {
	first, second := domain.NewRepoID(), domain.NewRepoID()
	raw, err := MarshalWebhookEvent(Event{RepositoryID: first, RepositoryIDs: []domain.RepoID{{}, second}})
	var payload WebhookEventPayload
	if err != nil || json.Unmarshal(raw, &payload) != nil || payload.RepositoryID != first.String() ||
		!slices.Equal(payload.RepositoryIDs, []string{second.String()}) {
		t.Fatalf("unexpected webhook repository scope: %s, %v", raw, err)
	}
	raw, err = MarshalWebhookEvent(Event{RepositoryIDs: []domain.RepoID{{}}})
	if err != nil || strings.Contains(string(raw), `"repositoryId`) {
		t.Fatalf("empty repository scope was serialized: %s, %v", raw, err)
	}
}
