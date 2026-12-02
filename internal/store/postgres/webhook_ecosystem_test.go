package postgres

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestLiveWebhookOutboxScopesAndPartialUpdate(t *testing.T) {
	s, repo, _ := publicationFixture(t, "raw")
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	other := domain.NewRepoID()
	secret := "test-signing-secret"
	headers := map[string]string{"Authorization": "Bearer receiver-credential"}
	add := func(name string, repositories []domain.RepoID, formats []string, enabled bool) domain.Webhook {
		wh, err := s.CreateWebhook(ctx, domain.Webhook{
			Name: repo.Name + "-" + name, URL: "https://receiver.example", Secret: secret, Headers: headers,
			RepositoryIDs: repositories, Formats: formats, Events: []string{"\u00A0 build.* \t", "build.published"}, Enabled: enabled,
		})
		must(err)
		t.Cleanup(func() {
			cleanup := context.Background()
			_, err := s.pool.Exec(cleanup, "DELETE FROM async_jobs WHERE kind='webhook_delivery' AND payload->>'webhookId'=$1", wh.ID.String())
			must(err)
			must(s.DeleteWebhook(cleanup, wh.ID))
		})
		return wh
	}
	both := add("both", []domain.RepoID{repo.ID}, []string{"raw"}, true)
	global := add("global", nil, nil, true)
	repoOnly := add("repo", []domain.RepoID{repo.ID}, nil, true)
	formatOnly := add("format", nil, []string{"raw"}, true)
	disabled := add("disabled", nil, nil, false)
	for _, tc := range []struct {
		name, action, body string
		want               []domain.WebhookID
	}{
		{"single scope", "build.published", `{"repositoryId":"` + repo.ID.String() + `","format":"RAW"}`, []domain.WebhookID{global.ID, both.ID, repoOnly.ID, formatOnly.ID}},
		{"multi scope", "build.promoted", `{"repositoryIds":["` + other.String() + `","` + repo.ID.String() + `"],"formats":[12,"maven","RAW"]}`, []domain.WebhookID{global.ID, both.ID, repoOnly.ID, formatOnly.ID}},
		{"missing repository", "build.published", `{"format":"raw","repositoryIds":{}}`, []domain.WebhookID{global.ID, formatOnly.ID}},
		{"missing format", "build.published", `{"repositoryId":"` + repo.ID.String() + `","formats":"raw"}`, []domain.WebhookID{global.ID, repoOnly.ID}},
		{"malformed repository array", "build.published", `{"repositoryIds":[5,{},null,"malformed"],"format":"raw"}`, []domain.WebhookID{global.ID, formatOnly.ID}},
		{"no matching scopes", "build.published", `{"repositoryId":"` + other.String() + `","format":"maven"}`, []domain.WebhookID{global.ID}},
		{"no action match", "asset.published", `{}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := spi.NewWebhookEventID()
			for range 2 {
				must(s.EnqueueWebhookEvent(ctx, id, tc.action, "tester", json.RawMessage(tc.body)))
			}
			rows, err := s.pool.Query(ctx, "SELECT payload->>'webhookId' FROM async_jobs WHERE kind='webhook_delivery' AND payload->>'eventId'=$1 AND payload->>'webhookId' IN ($2,$3,$4,$5,$6)", id.String(), global.ID.String(), both.ID.String(), repoOnly.ID.String(), formatOnly.ID.String(), disabled.ID.String())
			must(err)
			defer rows.Close()
			got := make(map[string]int)
			for rows.Next() {
				var wh string
				must(rows.Scan(&wh))
				got[wh]++
			}
			must(rows.Err())
			want := make(map[string]int)
			for _, wh := range tc.want {
				want[wh.String()] = 1
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("queued jobs = %v, want %v", got, want)
			}
		})
	}
	var beforeSecret, beforeHeaders string
	must(s.pool.QueryRow(ctx, "SELECT secret, headers FROM webhooks WHERE id=$1", both.ID).Scan(&beforeSecret, &beforeHeaders))
	if !strings.HasPrefix(beforeSecret, "enc:") || !strings.HasPrefix(beforeHeaders, "enc:") || strings.Contains(beforeHeaders, headers["Authorization"]) {
		t.Fatal("credentials were not stored as encrypted envelopes")
	}
	patched, err := s.UpdateWebhook(ctx, both.ID, domain.WebhookUpdate{Enabled: new(false), Formats: new([]string{}), RepositoryIDs: new([]domain.RepoID{})})
	must(err)
	if patched.Enabled || len(patched.Formats) != 0 || len(patched.RepositoryIDs) != 0 || patched.Secret != secret || !reflect.DeepEqual(patched.Headers, headers) || patched.UpdatedAt.Before(both.UpdatedAt) {
		t.Fatal("partial update did not preserve credentials or clear scopes")
	}
	var afterSecret, afterHeaders string
	must(s.pool.QueryRow(ctx, "SELECT secret, headers FROM webhooks WHERE id=$1", both.ID).Scan(&afterSecret, &afterHeaders))
	if beforeSecret != afterSecret || beforeHeaders != afterHeaders {
		t.Fatal("omitted credentials were rewritten")
	}
	list, err := s.ListEnabledWebhooks(ctx)
	must(err)
	for _, wh := range list {
		if wh.ID == both.ID {
			t.Fatal("disabled webhook still appears among enabled hooks")
		}
	}
	if _, err := s.UpdateWebhook(ctx, both.ID, domain.WebhookUpdate{Name: &global.Name}); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("expected name conflict, got %v", err)
	}
	patched, err = s.UpdateWebhook(ctx, both.ID, domain.WebhookUpdate{ClearSecret: true, ClearHeaders: true})
	must(err)
	if patched.Secret != "" || len(patched.Headers) != 0 {
		t.Fatal("credentials were not cleared")
	}
	if _, err := s.UpdateWebhook(ctx, domain.NewWebhookID(), domain.WebhookUpdate{}); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}
