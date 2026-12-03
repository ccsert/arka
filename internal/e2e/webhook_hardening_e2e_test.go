package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

func TestLiveWebhookDeliveryHistorySanitizesDiagnostics(t *testing.T) {
	f := newOperationsFixtureWithWebhookPolicy(t, true)
	const credential = "synthetic-receiver-credential"
	var returnMalformedLocation atomic.Bool
	firstReceiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Receiver-Credential") != credential {
			t.Error("missing test credential")
		}
		if returnMalformedLocation.Load() {
			w.Header().Set("Location", "http://[::1]:bad/"+credential)
		} else {
			w.Header().Set("Location", "/next")
		}
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer firstReceiver.Close()
	hook, err := f.auth.CreateWebhook(f.ctx, api.CreateWebhookRequest{
		Name: "delivery-diagnostics", URL: firstReceiver.URL, Events: []string{"asset.*"},
		Headers: map[string]string{"X-Receiver-Credential": credential},
	})
	mustOperations(t, err)
	ping, err := f.auth.TestWebhook(f.ctx, hook.ID)
	mustOperations(t, err)
	if ping.ErrorMessage != "webhook endpoint returned redirect HTTP 307" {
		t.Fatalf("unexpected redirect classification: %q", ping.ErrorMessage)
	}
	returnMalformedLocation.Store(true)
	malformedPing, err := f.auth.TestWebhook(f.ctx, hook.ID)
	mustOperations(t, err)
	if malformedPing.Success || strings.Contains(malformedPing.ErrorMessage, credential) {
		t.Fatalf("malformed Location response leaked credential: %+v", malformedPing)
	}
	if malformedPing.ErrorMessage != domain.WebhookErrorNetwork && malformedPing.ErrorMessage != "webhook endpoint returned redirect HTTP 307" {
		t.Fatalf("unexpected malformed Location classification: %q", malformedPing.ErrorMessage)
	}
	id, err := domain.ParseWebhookID(hook.ID)
	mustOperations(t, err)
	persisted := domain.WebhookDelivery{ID: domain.NewWebhookDeliveryID(), WebhookID: id, EventAction: "asset.published", ErrorMessage: credential}
	mustOperations(t, f.db.RecordWebhookAttempt(f.ctx, persisted, spi.NewWebhookEventID()))
	var stored string
	mustOperations(t, f.db.Pool().QueryRow(f.ctx, "SELECT error_message FROM webhook_deliveries WHERE id=$1", persisted.ID).Scan(&stored))
	if stored != domain.WebhookErrorNetwork {
		t.Fatal("new delivery row did not use a fixed diagnostic")
	}

	// A historical row can predate the guarded writer; direct store reads must sanitize it too.
	legacyID := domain.NewWebhookDeliveryID()
	_, err = f.db.Pool().Exec(f.ctx, `INSERT INTO webhook_deliveries (id, webhook_id, event_action, payload, error_message)
   VALUES ($1,$2,'asset.published','{}',$3)`, legacyID, id, credential)
	mustOperations(t, err)
	directRow, err := f.db.GetWebhookDelivery(f.ctx, legacyID)
	mustOperations(t, err)
	if directRow.ErrorMessage != domain.WebhookErrorNetwork || strings.Contains(directRow.ErrorMessage, credential) {
		t.Fatalf("GetWebhookDelivery did not sanitize legacy row: %q", directRow.ErrorMessage)
	}
	directList, err := f.db.ListWebhookDeliveries(f.ctx, id, 20)
	mustOperations(t, err)
	for _, row := range directList {
		if strings.Contains(row.ErrorMessage, credential) {
			t.Fatalf("ListWebhookDeliveries exposed raw diagnostic: %q", row.ErrorMessage)
		}
	}
	history, err := f.auth.ListWebhookDeliveries(f.ctx, hook.ID, nil)
	mustOperations(t, err)
	wire, err := json.Marshal(history)
	mustOperations(t, err)
	if history.Total != 4 || strings.Contains(string(wire), credential) {
		t.Fatal("delivery history exposed a private diagnostic or lost a row")
	}
	for _, attempt := range history.Items {
		if attempt.ID == legacyID.String() && attempt.ErrorMessage != domain.WebhookErrorNetwork {
			t.Fatal("legacy delivery was not sanitized on API read")
		}
	}
}

func TestLiveWebhookPatchRevalidatesQueuedAndReplayDeliveries(t *testing.T) {
	f := newOperationsFixtureWithWebhookPolicy(t, true)
	var oldRequests, newRequests atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/old":
			oldRequests.Add(1)
		case "/new":
			newRequests.Add(1)
		default:
			t.Error("unexpected receiver path")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	repo, other := domain.NewRepoID(), domain.NewRepoID()
	oldURL, newURL := receiver.URL+"/old", receiver.URL+"/new"
	hook, err := f.auth.CreateWebhook(f.ctx, api.CreateWebhookRequest{
		Name: "current-subscription", URL: oldURL, Events: []string{"asset.*"}, RepositoryIDs: []string{repo.String()}, Formats: []string{"raw"},
	})
	mustOperations(t, err)
	id, err := domain.ParseWebhookID(hook.ID)
	mustOperations(t, err)
	body, err := spi.MarshalWebhookEvent(spi.Event{Action: "asset.published", RepositoryID: repo, Format: "raw"})
	mustOperations(t, err)
	job := spi.WebhookJobPayload{WebhookID: id, EventAction: "asset.published", EventID: spi.NewWebhookEventID(), Payload: body, TargetVersion: 1}
	first, err := f.dispatch.DeliverQueued(f.ctx, job)
	mustOperations(t, err)
	if !first.Success {
		t.Fatal("initial event did not reach receiver")
	}
	ping, err := f.auth.TestWebhook(f.ctx, hook.ID)
	mustOperations(t, err)

	// Rotating secret without changing URL preserves target_version so legitimate replay still succeeds.
	rotatedSecret := "rotated-secret-same-url"
	_, err = f.auth.UpdateWebhook(f.ctx, hook.ID, api.UpdateWebhookRequest{Secret: &rotatedSecret})
	mustOperations(t, err)
	sameURLReplay, err := f.auth.ReplayWebhookDelivery(f.ctx, first.ID.String())
	mustOperations(t, err)
	if !sameURLReplay.Success || oldRequests.Load() != 3 || newRequests.Load() != 0 {
		t.Fatalf("same-URL replay failed after secret rotation: old=%d new=%d", oldRequests.Load(), newRequests.Load())
	}

	for _, tc := range []struct {
		name  string
		patch api.UpdateWebhookRequest
	}{
		{"events changed", api.UpdateWebhookRequest{Events: new([]string{"build.*"})}},
		{"repository changed", api.UpdateWebhookRequest{Events: new([]string{"asset.*"}), RepositoryIDs: new([]string{other.String()})}},
		{"format changed", api.UpdateWebhookRequest{RepositoryIDs: new([]string{repo.String()}), Formats: new([]string{"maven"})}},
		{"URL only changed", api.UpdateWebhookRequest{Formats: new([]string{"raw"}), URL: &newURL}},
		{"hook disabled", api.UpdateWebhookRequest{Enabled: new(false)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.auth.UpdateWebhook(f.ctx, hook.ID, tc.patch)
			mustOperations(t, err)
			_, err = f.dispatch.DeliverQueued(f.ctx, job)
			if !domain.IsCode(err, domain.ErrCodeInvalidState) {
				t.Fatalf("stale queued event returned %v", err)
			}
			_, err = f.auth.ReplayWebhookDelivery(f.ctx, first.ID.String())
			assertBuildProblem(t, err, http.StatusConflict, "invalid_state")
			if oldRequests.Load() != 3 || newRequests.Load() != 0 {
				t.Fatalf("stale requests reached receivers: old=%d new=%d", oldRequests.Load(), newRequests.Load())
			}
		})
	}
	_, err = f.auth.ReplayWebhookDelivery(f.ctx, ping.ID)
	assertBuildProblem(t, err, http.StatusConflict, "invalid_state")
	_, err = f.auth.UpdateWebhook(f.ctx, hook.ID, api.UpdateWebhookRequest{Enabled: new(true), Events: new([]string{"build.*"})})
	mustOperations(t, err)
	replay, err := f.auth.ReplayWebhookDelivery(f.ctx, ping.ID)
	mustOperations(t, err)
	if !replay.Success || newRequests.Load() != 1 {
		t.Fatal("enabled hook did not replay its test ping")
	}
}
