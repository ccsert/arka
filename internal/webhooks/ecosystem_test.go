package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestWebhookURLPolicy(t *testing.T) {
	for _, tc := range []struct {
		url             string
		public, private bool
	}{
		{"https://example.com/hooks", true, true}, {"http://8.8.8.8", true, true},
		{"http://[2606:4700::1111]", true, true}, {"http://192.168.1.2", false, true},
		{"http://[fd12::1]", false, true}, {"http://127.0.0.1", false, true},
		{"http://[::1]", false, true}, {"http://LOCALHOST./hook", false, true},
		{"http://team.localhost", false, true}, {"http://169.254.169.254", false, false},
		{"http://[::ffff:169.254.169.254]", false, false}, {"http://[fe80::1]", false, false},
		{"http://[fd00:ec2::254]", false, false}, {"http://0.0.0.0", false, false},
		{"http://[::]", false, false}, {"http://224.0.0.1", false, false},
		{"http://[ff02::1]", false, false}, {"http://user@example.com", false, false},
		{"http://example.com/#", false, false}, {"ftp://example.com", false, false}, {"https:///hook", false, false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			if (ValidateURL(tc.url, false) == nil) != tc.public || (ValidateURL(tc.url, true) == nil) != tc.private {
				t.Fatalf("unexpected policy for %s", tc.url)
			}
		})
	}
}

func TestWebhookDialPolicyPinsVettedIPs(t *testing.T) {
	for _, tc := range []struct {
		name         string
		addresses    []string
		allowPrivate bool
		expectedDial string
	}{
		{"public", []string{"8.8.8.8"}, false, "8.8.8.8:443"},
		{"mixed DNS answers", []string{"8.8.8.8", "127.0.0.1"}, false, ""},
		{"private disabled", []string{"10.2.0.1"}, false, ""},
		{"private enabled", []string{"10.2.0.1"}, true, "10.2.0.1:443"},
		{"loopback enabled", []string{"::1"}, true, "[::1]:443"},
		{"metadata with private opt-in", []string{"::ffff:169.254.169.254"}, true, ""},
		{"IPv6 metadata with private opt-in", []string{"fd00:ec2::254"}, true, ""},
		{"link local with private opt-in", []string{"fe80::15"}, true, ""},
		{"no answers", nil, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
				if network != "ip" || host != "webhook.example" {
					t.Fatalf("unexpected lookup: %q %q", network, host)
				}
				var out []netip.Addr
				for _, value := range tc.addresses {
					out = append(out, netip.MustParseAddr(value))
				}
				return out, nil
			}
			var dialed string
			sentinel := errors.New("simulated dial result")
			dial := guardedDial(tc.allowPrivate, lookup, func(_ context.Context, _, addr string) (net.Conn, error) {
				dialed = addr
				return nil, sentinel
			})
			_, err := dial(t.Context(), "tcp", "webhook.example:443")
			if dialed != tc.expectedDial || err == nil || errors.Is(err, sentinel) != (tc.expectedDial != "") {
				t.Fatalf("dialed %q, error %v", dialed, err)
			}
		})
	}
}

func TestWebhookHeaderValidation(t *testing.T) {
	ok := map[string]string{"Authorization": "Bearer example", "X-Custom": strings.Repeat("v", 2048), "X-A!#$%&'*+-.^_`|~": "ok"}
	if err := ValidateHeaders(ok); err != nil {
		t.Fatal(err)
	}
	bad := []map[string]string{
		{"": "x"}, {"contains space": "x"}, {"carriage\rreturn": "x"}, {strings.Repeat("a", 129): "x"},
		{"a": "bad\r\nline"}, {"a": "bad\x00"}, {"a": strings.Repeat("a", 2049)}, {"X-Header": "a", "x-header": "b"},
	}
	for _, header := range []string{"HOST", "content-length", "Transfer-Encoding", "Connection", "Keep-Alive",
		"Proxy-Authorization", "TE", "Trailer", "Upgrade", "Content-Type", "User-Agent", "x-ArkA-Signature-256",
	} {
		bad = append(bad, map[string]string{header: "x"})
	}
	tooMany := make(map[string]string)
	for key := 'a'; key <= 'u'; key++ {
		tooMany[string(key)] = "x"
	}
	for _, values := range append(bad, tooMany) {
		if err := ValidateHeaders(values); err == nil {
			t.Errorf("invalid headers accepted: %v", values)
		}
	}
}

func TestWebhookPingRecordsAttemptAndDoesNotFollowRedirect(t *testing.T) {
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("redirect target was contacted")
	}))
	defer receiver.Close()
	hook := domain.Webhook{Name: "integration", Enabled: true, Secret: "signing", Headers: map[string]string{"Authorization": "Bearer custom"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var ev spi.WebhookEventPayload
		if err != nil || json.Unmarshal(body, &ev) != nil || ev.Action != "webhook.ping" || ev.Actor != "operator" ||
			ev.ResourceID != hook.ID.String() || ev.ResourceType != "webhook" || ev.Outcome != "success" ||
			!strings.Contains(string(ev.Detail), `"test":true`) ||
			!VerifySignature(hook.Secret, body, r.Header.Get(HeaderSignature)) || r.Header.Get(HeaderEvent) != ev.Action ||
			r.Header.Get("Authorization") != "Bearer custom" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected signed ping")
		}
		http.Redirect(w, r, receiver.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	hook.URL = server.URL
	db := newMemWebhookStore()
	hook, err := db.CreateWebhook(t.Context(), hook)
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(db, true)
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })
	attempt, err := d.TestWebhook(t.Context(), hook.ID, "operator")
	if err != nil || attempt.Success || attempt.StatusCode != http.StatusTemporaryRedirect ||
		attempt.ErrorMessage != "webhook endpoint returned redirect HTTP 307" {
		t.Fatalf("unexpected ping result: %#v, %v", attempt, err)
	}
	persisted, err := db.GetWebhookDelivery(t.Context(), attempt.ID)
	if err != nil || persisted.EventAction != "webhook.ping" || persisted.WebhookID != hook.ID {
		t.Fatalf("unexpected persisted attempt: %#v, %v", persisted, err)
	}
	replay, err := d.ReplayDelivery(t.Context(), attempt.ID)
	if err != nil || replay.ID == attempt.ID || replay.EventAction != attempt.EventAction {
		t.Fatalf("unexpected replay: %#v, %v", replay, err)
	}
	if _, err := d.TestWebhook(t.Context(), domain.NewWebhookID(), "operator"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("expected not found for missing webhook: %v", err)
	}
}

func TestWebhookScopeMatching(t *testing.T) {
	id, other := domain.NewRepoID(), domain.NewRepoID()
	hook := domain.Webhook{Enabled: true, Events: []string{" build.* "}, RepositoryIDs: []domain.RepoID{id}, Formats: []string{"sample"}}
	for _, tc := range []struct {
		event   spi.Event
		matched bool
	}{
		{spi.Event{Action: "build.published", RepositoryID: id, Format: "SAMPLE"}, true},
		{spi.Event{Action: "build.promoted", RepositoryIDs: []domain.RepoID{other, id}, Formats: []string{"SAMPLE"}}, true},
		{spi.Event{Action: "build.published", RepositoryID: other, Format: "sample"}, false},
		{spi.Event{Action: "build.published", RepositoryID: id, Format: "other"}, false},
		{spi.Event{Action: "build.published", RepositoryID: id}, false},
		{spi.Event{Action: "build.published", Format: "sample"}, false},
		{spi.Event{Action: "asset.published", RepositoryID: id, Format: "sample"}, false},
	} {
		if matched := matchesWebhook(hook, tc.event); matched != tc.matched {
			t.Errorf("event %#v matched=%v, want %v", tc.event, matched, tc.matched)
		}
	}
	hook.Enabled = false
	if matchesWebhook(hook, spi.Event{Action: "build.published", RepositoryID: id, Format: "sample"}) {
		t.Fatal("disabled hook matched")
	}
}

func TestWebhookCatalog(t *testing.T) {
	entries := Catalog()
	seen := make(map[string]EventCatalogEntry)
	for _, entry := range entries {
		if entry.Action == "" || entry.Category == "" || entry.Description == "" || !json.Valid(entry.ExampleDetail) {
			t.Fatalf("invalid entry: %+v", entry)
		}
		if _, ok := seen[entry.Action]; ok {
			t.Fatalf("duplicate action %s", entry.Action)
		}
		seen[entry.Action] = entry
	}
	for _, action := range []string{"asset.published", "asset.deleted", "asset.properties.deleted",
		"build.published", "build.promoted", "repository.directory.delete", "retention.run", "security.scan.completed"} {
		if entry := seen[action]; !entry.SupportsRepositoryFilter || !entry.SupportsFormatFilter {
			t.Errorf("%s missing or has incomplete scope support", action)
		}
	}
	for _, action := range []string{"blob_gc.run", "migration_source.create", "webhook.ping"} {
		if entry := seen[action]; entry.Action == "" || entry.SupportsRepositoryFilter || entry.SupportsFormatFilter {
			t.Errorf("%s missing or has unexpected scope support", action)
		}
	}
}

type webhookRoundTripper func(*http.Request) (*http.Response, error)

func (fn webhookRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestQueuedWebhookRechecksScopeBeforeSending(t *testing.T) {
	db := newMemWebhookStore()
	repo := domain.NewRepoID()
	wh, err := db.CreateWebhook(t.Context(), domain.Webhook{
		URL: "https://receiver.example/hook", Enabled: true, Events: []string{"asset.*"}, RepositoryIDs: []domain.RepoID{repo}, Formats: []string{"raw"},
	})
	if err != nil {
		t.Fatal(err)
	}
	sent := 0
	dispatcher := NewDispatcher(db, false)
	dispatcher.httpClient.Transport = webhookRoundTripper(func(r *http.Request) (*http.Response, error) {
		sent++
		if r.URL.String() != wh.URL || r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	})
	t.Cleanup(func() { _ = dispatcher.Shutdown(context.Background()) })
	job := spi.WebhookJobPayload{
		WebhookID: wh.ID, EventAction: "asset.published", EventID: spi.NewWebhookEventID(),
		Payload: json.RawMessage(`{"format":"raw"}`),
	}
	if _, err := dispatcher.DeliverQueued(t.Context(), job); !domain.IsCode(err, domain.ErrCodeInvalidState) || sent != 0 {
		t.Fatalf("out-of-scope event reached the transport or returned the wrong error: %v", err)
	}
	job.Payload = json.RawMessage(`{"repositoryId":"` + repo.String() + `","format":"raw"}`)
	attempt, err := dispatcher.DeliverQueued(t.Context(), job)
	if err != nil || sent != 1 || !attempt.Success {
		t.Fatalf("in-scope event did not use the explicit client: %+v, %v", attempt, err)
	}
}

func TestPrivateWebhookPolicyRejectsMetadataAndZonedAddresses(t *testing.T) {
	for _, raw := range []string{
		"fd00:ec2::23", "fd00:ec2::254", "169.254.169.254", "169.254.170.23", "169.254.170.2",
		"100.100.100.200", "fe80::1", "::", "224.0.0.1", "::ffff:1.1.1.1%lo0",
	} {
		t.Run(raw, func(t *testing.T) {
			for _, allowPrivate := range []bool{false, true} {
				host := strings.ReplaceAll(raw, "%", "%25")
				url := "http://" + net.JoinHostPort(host, "80")
				if err := ValidateURL(url, allowPrivate); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
					t.Fatalf("unexpected validation result: %v", err)
				}
				dial := guardedDial(allowPrivate, func(context.Context, string, string) ([]netip.Addr, error) {
					return []netip.Addr{netip.MustParseAddr(raw)}, nil
				}, func(context.Context, string, string) (net.Conn, error) {
					t.Error("a blocked address reached the dialer")
					return nil, errors.New("unexpected dial")
				})
				if _, err := dial(t.Context(), "tcp", "receiver.example:80"); !errors.Is(err, errWebhookNetworkPolicy) {
					t.Fatalf("unexpected resolver policy result: %v", err)
				}
			}
		})
	}
}

func TestWebhookTransportErrorDetailsAreNotPersisted(t *testing.T) {
	const privateDiagnostic = "simulated-private-diagnostic"
	db := newMemWebhookStore()
	wh, err := db.CreateWebhook(t.Context(), domain.Webhook{
		URL: "https://receiver.example", Headers: map[string]string{"X-Test-Credential": privateDiagnostic},
	})
	if err != nil {
		t.Fatal(err)
	}
	d := NewDispatcher(db, false)
	d.httpClient.Transport = webhookRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-Test-Credential") != privateDiagnostic {
			t.Error("expected header on outgoing request")
		}
		return nil, errors.New(privateDiagnostic)
	})
	t.Cleanup(func() { _ = d.Shutdown(context.Background()) })
	attempt, err := d.TestWebhook(t.Context(), wh.ID, "operator")
	if err != nil || attempt.ErrorMessage != domain.WebhookErrorNetwork || attempt.Success {
		t.Fatalf("unexpected attempt status: %q, %v", attempt.ErrorMessage, err)
	}
	history, err := db.GetWebhookDelivery(t.Context(), attempt.ID)
	if err != nil || history.ErrorMessage != domain.WebhookErrorNetwork {
		t.Fatal("persisted attempt did not use a fixed message")
	}
}
