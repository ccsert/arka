package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/webhooks"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveWebhookEcosystem(t *testing.T) {
	f := newOperationsFixtureWithWebhookPolicy(t, true)
	ctx, admin := f.ctx, f.auth
	const secret = "initial-hook-secret"
	const authorization = "Bearer initial-receiver-credential"
	const rotatedSecret = "rotated-hook-secret"
	const rotatedAuthorization = "Bearer rotated-receiver-credential"
	const sourcePath = "build/a.tar"
	const otherPath = "org/example/1/example-1.jar"

	publicServer := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.db}).Handler())
	defer publicServer.Close()
	publicClient := client.New(publicServer.URL, admin.Token)
	for _, target := range []string{"http://127.0.0.1:9000/hook", "http://169.254.169.254/hook", "http://[fd00:ec2::254]/hook"} {
		_, err := publicClient.CreateWebhook(ctx, api.CreateWebhookRequest{Name: "rejected", URL: target, Events: []string{"*"}})
		assertBuildProblem(t, err, http.StatusBadRequest, "invalid_input")
	}

	newRepo := func(name, format string) api.Repository {
		t.Helper()
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Format: format, Type: "hosted"})
		mustOperations(t, err)
		return repo
	}
	source, target, other := newRepo("webhook-source", "raw"), newRepo("webhook-target", "raw"), newRepo("webhook-other", "maven")
	type receivedEvent struct {
		sink    string
		payload spi.WebhookEventPayload
	}
	received := make(chan receivedEvent, 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		var payload spi.WebhookEventPayload
		if err != nil || json.Unmarshal(raw, &payload) != nil {
			t.Error("invalid received webhook body")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		sign, auth := secret, authorization
		if payload.Action == "webhook.ping" {
			sign, auth = rotatedSecret, rotatedAuthorization
		}
		if r.Header.Get("Authorization") != auth || !webhooks.VerifySignature(sign, raw, r.Header.Get(webhooks.HeaderSignature)) ||
			r.Header.Get(webhooks.HeaderEvent) != payload.Action || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get(webhooks.HeaderAttemptID) == "" || r.Header.Get(webhooks.HeaderEventID) == "" {
			t.Error("invalid signed headers on webhook")
		}
		received <- receivedEvent{r.URL.Path, payload}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	add := func(name string, ids, formats []string) api.Webhook {
		t.Helper()
		wh, err := admin.CreateWebhook(ctx, api.CreateWebhookRequest{
			Name: name, URL: server.URL + "/" + name, Secret: secret, Events: []string{"asset.*", "build.*"},
			RepositoryIDs: ids, Formats: formats, Headers: map[string]string{"Authorization": authorization, "X-Recipient": name},
		})
		mustOperations(t, err)
		if !wh.HasSecret || !slices.Equal(wh.HeaderNames, []string{"Authorization", "X-Recipient"}) || wh.RepositoryIDs == nil || wh.Formats == nil {
			t.Fatalf("unexpected create response: %+v", wh)
		}
		var storedHeaders string
		mustOperations(t, f.db.Pool().QueryRow(ctx, "SELECT headers FROM webhooks WHERE id=$1", wh.ID).Scan(&storedHeaders))
		if !strings.HasPrefix(storedHeaders, "enc:") || strings.Contains(storedHeaders, authorization) {
			t.Fatal("receiver credential was not encrypted")
		}
		return wh
	}
	scoped, global := add("scoped", []string{source.ID}, []string{" RAW "}), add("global", nil, nil)
	if !slices.Equal(scoped.Formats, []string{"raw"}) {
		t.Fatalf("format was not normalized: %+v", scoped.Formats)
	}
	listed, err := admin.ListWebhooks(ctx)
	mustOperations(t, err)
	if listed.Total != 2 {
		t.Fatalf("unexpected list result: %+v", listed)
	}

	upload := func(repo api.Repository, path string) {
		t.Helper()
		mustOperations(t, admin.UploadAsset(ctx, repo.Name, path, strings.NewReader("artifact fixture"), "application/octet-stream"))
	}
	upload(source, sourcePath)
	upload(other, otherPath)
	sourceID, err := domain.ParseRepoID(source.ID)
	mustOperations(t, err)
	asset, err := f.db.GetAssetByPath(ctx, sourceID, sourcePath)
	mustOperations(t, err)
	_, err = admin.SetAssetProperties(ctx, source.ID, asset.ID.String(), api.SetAssetPropertiesRequest{Properties: []api.PropertyEntry{{Key: "team", Value: "build"}}})
	mustOperations(t, err)
	mustOperations(t, admin.DeleteAssetProperty(ctx, source.ID, asset.ID.String(), "team"))
	build, err := admin.CreateBuild(ctx, api.CreateBuildRequest{Name: "fixture", Number: "1", Status: "success", Artifacts: []api.BuildArtifactReference{
		{RepositoryID: source.ID, Path: sourcePath}, {RepositoryID: other.ID, Path: otherPath},
	}})
	mustOperations(t, err)
	promotion, err := admin.PromoteBuild(ctx, build.ID, api.PromoteBuildRequest{
		SourceRepositoryID: source.ID, TargetRepositoryID: target.ID, EnforcePolicyGate: new(false),
	})
	mustOperations(t, err)
	if promotion.Status != "completed" {
		t.Fatalf("unexpected promotion: %+v", promotion)
	}
	mustOperations(t, admin.DeleteRepositoryAsset(ctx, source.ID, &client.DeleteRepositoryAssetParams{Path: sourcePath}))

	worker := jobs.NewWorker(jobs.Options{Store: f.db, Repositories: f.kernel, Webhooks: f.dispatch, ReplicaID: "webhook-ecosystem",
		Concurrency: 3, PollInterval: 20 * time.Millisecond, LeaseTTL: 3 * time.Second,
	})
	worker.Start()
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mustOperations(t, worker.Shutdown(cleanup))
	})
	want := map[string]map[string]int{
		"/global": {"asset.published": 3, "asset.properties.updated": 1, "asset.properties.deleted": 1, "asset.deleted": 1, "build.published": 1, "build.promoted": 1},
		"/scoped": {"asset.published": 1, "asset.properties.updated": 1, "asset.properties.deleted": 1, "asset.deleted": 1, "build.published": 1, "build.promoted": 1},
	}
	expectedDeliveries := 0
	for _, actions := range want {
		for _, count := range actions {
			expectedDeliveries += count
		}
	}
	for range expectedDeliveries {
		select {
		case hit := <-received:
			event := hit.payload
			remaining := want[hit.sink]
			if remaining[event.Action] == 0 {
				t.Fatalf("unexpected event %s on %s: %+v", event.Action, hit.sink, event)
			}
			remaining[event.Action]--
			switch event.Action {
			case "build.published":
				if !slices.Equal(event.RepositoryIDs, []string{source.ID, other.ID}) || !slices.Equal(event.Formats, []string{"raw", "maven"}) {
					t.Fatalf("incorrect build scope %+v", event)
				}
			case "build.promoted":
				if event.RepositoryID != target.ID || event.RepositoryName != target.Name || event.Format != "raw" ||
					!slices.Equal(event.RepositoryIDs, []string{source.ID, target.ID}) || !slices.Equal(event.Formats, []string{"raw"}) {
					t.Fatalf("incorrect promotion scope %+v", event)
				}
			default:
				if hit.sink == "/scoped" && (event.RepositoryID != source.ID || event.RepositoryName != source.Name || event.Format != "raw") {
					t.Fatalf("incorrect scoped asset delivery: %+v", event)
				}
			}
		case <-ctx.Done():
			t.Fatalf("pending events: %v", want)
		}
	}
	// The receiver can observe the request before the worker persists the attempt.
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		var queued, successful int
		mustOperations(t, f.db.Pool().QueryRow(ctx, `
   SELECT count(*), count(*) FILTER (WHERE status = 'succeeded')
   FROM async_jobs WHERE kind = 'webhook_delivery' AND payload->>'webhookId' IN ($1,$2)
   `, scoped.ID, global.ID).Scan(&queued, &successful))
		if queued != expectedDeliveries {
			t.Fatalf("queued webhook jobs = %d, want %d", queued, expectedDeliveries)
		}
		if successful == expectedDeliveries {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("only %d of %d webhook jobs succeeded", successful, expectedDeliveries)
		}
	}

	for action, count := range map[string]int64{"asset.published": 3, "asset.properties.updated": 2, "asset.properties.deleted": 0, "asset.deleted": 1, "build.published": 1, "build.promoted": 1} {
		audits, err := admin.ListAuditEvents(ctx, &client.ListAuditEventsParams{Action: &action})
		mustOperations(t, err)
		if audits.Total != count {
			t.Fatalf("%s audit count %d, want %d", action, audits.Total, count)
		}
	}
	wh, err := admin.UpdateWebhook(ctx, scoped.ID, api.UpdateWebhookRequest{
		Events: new([]string{"repository.*"}), Enabled: new(false), RepositoryIDs: new([]string{target.ID}), Formats: new([]string{"maven"}),
		Secret: new(rotatedSecret), Headers: new(map[string]string{"Authorization": rotatedAuthorization}),
	})
	mustOperations(t, err)
	if wh.Enabled || !wh.HasSecret || !slices.Equal(wh.RepositoryIDs, []string{target.ID}) || !slices.Equal(wh.Events, []string{"repository.*"}) ||
		!slices.Equal(wh.Formats, []string{"maven"}) || !slices.Equal(wh.HeaderNames, []string{"Authorization"}) {
		t.Fatalf("unexpected patch read-back: %+v", wh)
	}
	get, err := admin.GetWebhook(ctx, scoped.ID)
	mustOperations(t, err)
	if get.UpdatedAt != wh.UpdatedAt || get.Enabled {
		t.Fatalf("unexpected GET result: %+v", get)
	}
	ping, err := admin.TestWebhook(ctx, scoped.ID)
	mustOperations(t, err)
	if !ping.Success || ping.EventAction != "webhook.ping" || ping.StatusCode != http.StatusNoContent {
		t.Fatalf("ping failed: %+v", ping)
	}
	select {
	case hit := <-received:
		if hit.sink != "/scoped" || hit.payload.Action != "webhook.ping" || hit.payload.ResourceID != scoped.ID {
			t.Fatalf("unexpected delivery: %+v", hit)
		}
	case <-ctx.Done():
		t.Fatal("ping was not received")
	}
	deliveries, err := admin.ListWebhookDeliveries(ctx, scoped.ID, nil)
	mustOperations(t, err)
	if deliveries.Total != 7 || !slices.ContainsFunc(deliveries.Items, func(d api.WebhookDelivery) bool { return d.ID == ping.ID }) {
		t.Fatalf("unexpected scoped delivery history: %+v", deliveries)
	}
	globalDeliveries, err := admin.ListWebhookDeliveries(ctx, global.ID, nil)
	mustOperations(t, err)
	if globalDeliveries.Total != 8 {
		t.Fatalf("unexpected global delivery count: %d", globalDeliveries.Total)
	}
	catalog, err := admin.ListWebhookEvents(ctx)
	mustOperations(t, err)
	if catalog.Total != len(catalog.Items) || !slices.ContainsFunc(catalog.Items, func(entry api.WebhookEventCatalogEntry) bool {
		return entry.Action == "build.promoted" && entry.SupportsRepositoryFilter && entry.SupportsFormatFilter
	}) {
		t.Fatalf("unexpected catalog: %+v", catalog)
	}
	cleared, err := admin.UpdateWebhook(ctx, scoped.ID, api.UpdateWebhookRequest{
		RepositoryIDs: new([]string{}), Formats: new([]string{}), ClearSecret: true, ClearHeaders: true,
	})
	mustOperations(t, err)
	if cleared.HasSecret || cleared.HeaderNames == nil || len(cleared.HeaderNames) != 0 || cleared.Formats == nil || len(cleared.Formats) != 0 ||
		cleared.RepositoryIDs == nil || len(cleared.RepositoryIDs) != 0 {
		t.Fatalf("unexpected cleared configuration: %+v", cleared)
	}
}
