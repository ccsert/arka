package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/pkg/api"
)

func TestRetentionPreflight(t *testing.T) {
	setupConfig(t, "")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		q := r.URL.Query()
		if r.Method != http.MethodGet || q.Get("limit") != "200" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/audits":
			from, e1 := time.Parse(time.RFC3339Nano, q.Get("from"))
			to, e2 := time.Parse(time.RFC3339Nano, q.Get("to"))
			if e1 != nil || e2 != nil || to.Sub(from) != 48*time.Hour || q.Get("action") != "retention.run" {
				t.Error(q)
			}
			items := []api.AuditEvent{}
			add := func(action, outcome, detail string) {
				items = append(items, api.AuditEvent{ID: fmt.Sprintf("event-%d", len(items)), Actor: "ci", Action: action, ResourceID: "repo", Outcome: outcome, Detail: json.RawMessage(detail), CreatedAt: to.Add(-time.Duration(len(items)) * time.Second)})
			}
			add("retention.run", "success", `{"dryRun":false,"secret":"do-not-print"}`)
			add("retention.run", "success", `{"dryRun":false,"planId":"confirmed"}`)
			add("retention.run.unconfirmed", "denied", `{"operation":"run"}`)
			add("retention.run.unconfirmed", "denied", `{"operation":"enqueue"}`)
			add("retention.run", "success", `{}`)
			for len(items) < 200 {
				add("retention.run", "success", `{"dryRun":true}`)
			}
			add("retention.run", "success", `{"dryRun":false}`)
			switch q.Get("offset") {
			case "0":
				items = items[:200]
			case "200":
				items = items[200:]
			default:
				t.Error(q)
			}
			json.NewEncoder(w).Encode(api.AuditEventList{Items: items, Total: 201})
		case "/api/v1/jobs":
			if q.Get("kind") != "retention_run" || q.Get("offset") != "0" {
				t.Error(q)
			}
			status := q.Get("status")
			var items []api.AsyncJob
			add := func(id, actor, payload string) {
				items = append(items, api.AsyncJob{ID: id, RepoID: "repo", Status: status, Kind: "retention_run", CreatedBy: actor, Payload: json.RawMessage(payload)})
			}
			switch status {
			case "queued":
				add("old", "system", `{}`)
				add("dry", "ci", `{"dryRun":true}`)
				add("auto", "system", `{"scheduledPolicyVersion":"2026-12-23T07:00:00Z"}`)
			case "running":
				add("manual", "ci", `{"dryRun":false}`)
				add("invalid", "ci", `{"scheduledPolicyVersion":"invalid"}`)
			default:
				t.Error(q)
			}
			json.NewEncoder(w).Encode(api.AsyncJobList{Items: items, Total: int64(len(items))})
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	out, err := run(t, "--url", server.URL, "retention", "preflight", "--days", "2", "--json", "--fail-on-findings")
	if err == nil || !strings.Contains(err.Error(), "findings") || requests.Load() != 4 || strings.Contains(out, "do-not-print") {
		t.Fatal(err, out)
	}
	var report struct {
		Total, AuditsChecked, ActiveJobsChecked int
		Items                                   []struct {
			Reason, AuditID, JobID string
			Count                  int
		}
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Total != 7 || report.AuditsChecked != 201 || report.ActiveJobsChecked != 5 || len(report.Items) != 7 {
		t.Fatal(out)
	}
	for i, want := range []string{"legacy_execution", "rejected_run", "rejected_enqueue", "unknown_audit", "unversioned_job", "unversioned_job", "unknown_job"} {
		if report.Items[i].Reason != want {
			t.Fatal(out)
		}
	}
	if report.Items[0].AuditID != "event-0" || report.Items[0].Count != 2 || report.Items[5].JobID != "manual" {
		t.Fatal(out)
	}
}

func TestRetentionPreflightNeverReportsIncompleteScans(t *testing.T) {
	setupConfig(t, "")
	for _, scenario := range []string{"forbidden", "short", "duplicate", "changed", "missingAudits", "missingJobs", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/api/v1/jobs" {
					if scenario == "missingJobs" {
						fmt.Fprint(w, `{}`)
						return
					}
					if scenario == "forbidden" {
						http.Error(w, "forbidden", 403)
						return
					}
					fmt.Fprint(w, `{"items":[],"total":0}`)
					return
				}
				switch scenario {
				case "forbidden":
					fmt.Fprint(w, `{"items":[{"id":"legacy","action":"retention.run"}],"total":1}`)
				case "short":
					fmt.Fprint(w, `{"items":[],"total":1}`)
				case "duplicate":
					fmt.Fprint(w, `{"items":[{"id":"a"},{"id":"a"}],"total":2}`)
				case "changed":
					if r.URL.Query().Get("offset") != "0" {
						fmt.Fprint(w, `{"items":[],"total":200}`)
						return
					}
					var items []api.AuditEvent
					for i := range 200 {
						items = append(items, api.AuditEvent{ID: fmt.Sprint(i)})
					}
					json.NewEncoder(w).Encode(api.AuditEventList{Items: items, Total: 201})
				case "missingAudits":
					fmt.Fprint(w, `{"items":null,"total":0}`)
				case "missingJobs", "empty":
					fmt.Fprint(w, `{"items":[],"total":0}`)
				}
			}))
			defer server.Close()
			out, err := run(t, "--url", server.URL, "retention", "preflight", "--json", "--fail-on-findings")
			if scenario == "empty" {
				if err != nil || !strings.Contains(out, `"items": []`) || !strings.Contains(out, `"total": 0`) {
					t.Fatal(out, err)
				}
			} else if err == nil || out != "" {
				t.Fatalf("partial report %q, %v", out, err)
			}
		})
	}
}

func TestRetentionExecutionRequiresConfirmationAcrossCLIInputs(t *testing.T) {
	setupConfig(t, "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request: %s", r.URL) }))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "run.json")
	if err := os.WriteFile(file, []byte(`{"dryRun":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"retention", "run", "repo", "--dry-run=false"},
		{"retention", "run", "repo", "--data", "@" + file},
		{"retention", "run", "repo", file},
		{"retention", "run", "repo", "--data", `{"planId":"p"}`},
		{"retention", "run", "repo", "--data", `{"dryRun":false,"planId":"p","draft":{}}`},
		{"retention", "run", "repo", "--dry-run", "--data", `{"dryRun":false,"planId":"p"}`},
		{"api", "call", "runRepositoryRetention", "--param", "id=repo", "--data", `{"dryRun":false}`},
		{"jobs", "enqueue", "retention_run", "--repo-id", "repo"},
		{"jobs", "enqueue", "--data", `{"kind":"retention_run","repoId":"repo"}`},
		{"api", "call", "enqueueJob", "--data", `{"kind":"retention_run","dryRun":false}`},
		{"retention", "preflight", "--days", "0"},
		{"retention", "preflight", "--since", "invalid"},
		{"retention", "preflight", "--since", "2999-01-01T00:00:00Z"},
		{"retention", "preflight", "--since", time.Now().Add(-time.Hour).Format(time.RFC3339), "--days", "2"},
	} {
		if _, err := run(t, append([]string{"--url", server.URL}, args...)...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestRetentionPreflightSinceOnlyLimitsAudits(t *testing.T) {
	setupConfig(t, "")
	start := time.Now().UTC().Add(-time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/audits":
			if q.Get("from") != start.Format(time.RFC3339Nano) {
				t.Error(q)
			}
		case "/api/v1/jobs":
			if q.Has("from") || q.Has("to") {
				t.Error(q)
			}
			if q.Get("status") == "queued" {
				fmt.Fprint(w, `{"items":[{"id":"old","kind":"retention_run","repoId":"r","createdAt":"2000-01-01T00:00:00Z","status":"queued","payload":{}}],"total":1}`)
				return
			}
		default:
			t.Error(r.URL)
		}
		fmt.Fprint(w, `{"items":[],"total":0}`)
	}))
	defer server.Close()
	out, err := run(t, "--url", server.URL, "retention", "preflight", "--since", start.In(time.FixedZone("local", 8*3600)).Format(time.RFC3339Nano))
	if err != nil || !strings.Contains(out, "unversioned_job") || !strings.Contains(out, "queued") {
		t.Fatal(err, out)
	}
}
