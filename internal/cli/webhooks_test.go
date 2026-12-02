package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/pkg/api"
)

func TestWebhookCLIFlagsAndJSONOutput(t *testing.T) {
	setupConfig(t, "")
	const id = "faddac5b-c5b4-4761-9178-266a2829abbd"
	const otherID = "2dbe38f3-d14a-4af6-8cc1-d7aecff9ae23"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/webhooks":
			var in api.CreateWebhookRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Name != "ci" || in.URL != "https://receiver.example" ||
				!slices.Equal(in.Events, []string{"build.*"}) || !slices.Equal(in.RepositoryIDs, []string{id, otherID}) ||
				!slices.Equal(in.Formats, []string{"raw", "maven"}) || in.Headers["Authorization"] != "Bearer a=b,c" || in.Headers["X-Project"] != "ci" ||
				in.Enabled == nil || *in.Enabled {
				t.Error("create request did not preserve repeated filter and header flags")
			}
		case "PATCH /api/v1/webhooks/" + id:
			var in api.UpdateWebhookRequest
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Enabled == nil || *in.Enabled ||
				!in.ClearSecret || !in.ClearHeaders || in.RepositoryIDs == nil || len(*in.RepositoryIDs) != 0 ||
				in.Formats == nil || len(*in.Formats) != 0 || in.Secret != nil || in.Name != nil ||
				in.URL != nil || in.Events != nil || in.Headers != nil {
				t.Error("update request did not encode a sparse patch with explicit clears")
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"id":"`+id+`","headerNames":[]}`)
	}))
	defer server.Close()

	run := func(args ...string) (api.Webhook, error) {
		t.Helper()
		var out bytes.Buffer
		cmd := cli.NewRootCmd()
		cmd.SetOut(&out)
		cmd.SetArgs(append([]string{"--url", server.URL, "--token", "test", "--json", "webhook"}, args...))
		if err := cmd.Execute(); err != nil {
			return api.Webhook{}, err
		}
		var result api.Webhook
		err := json.Unmarshal(out.Bytes(), &result)
		return result, err
	}
	for _, args := range [][]string{
		{"create", "--name", "ci", "--target-url", "https://receiver.example", "--event", "build.*",
			"--repo-id", id, "--repo-id", otherID, "--format", "raw", "--format", "maven", "--header", "Authorization=Bearer a=b,c", "--header", "X-Project=ci", "--enabled=false"},
		{"update", id, "--enabled=false", "--clear-secret", "--clear-repos", "--clear-formats", "--clear-headers"},
	} {
		result, err := run(args...)
		if err != nil || result.ID != id || result.HeaderNames == nil {
			t.Fatalf("unexpected CLI result %+v: %v", result, err)
		}
	}
	if _, err := run("update", id, "--clear-headers", "--header", "X-Project=ci"); err == nil {
		t.Fatal("conflicting replacement and clear flags were accepted")
	}
}
