package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

type readinessTestStore struct{ spi.Store }

func (readinessTestStore) Health(context.Context) error { return nil }

type readinessTestBlobStore struct{ spi.BlobStore }

func (readinessTestBlobStore) Health(context.Context) error { return nil }
func (readinessTestBlobStore) Driver() string               { return "test" }

type unavailableHealthBlobStore struct {
	readinessTestBlobStore
	checks int
}

func (s *unavailableHealthBlobStore) Health(context.Context) error {
	s.checks++
	return errors.New("blob storage unreachable")
}

type unavailableHealthStore struct {
	spi.Store
	checks int
}

func (s *unavailableHealthStore) Health(context.Context) error {
	s.checks++
	return errors.New("PostgreSQL unreachable")
}

func TestLivenessDoesNotCheckPostgres(t *testing.T) {
	store := &unavailableHealthStore{}
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: auth.NewService(nil, "health-test-key", time.Hour)})
	handler := NewServer(ServerOptions{Kernel: kernel}).Handler()

	live := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health/live", nil)
	req.Header.Set("Authorization", "Bearer expired-token")
	handler.ServeHTTP(live, req)
	var health api.HealthResponse
	if err := json.Unmarshal(live.Body.Bytes(), &health); err != nil || live.Code != http.StatusOK || health.Status != "ok" || store.checks != 0 {
		t.Fatalf("liveness returned %d %s with %d database checks (decode error %v)", live.Code, live.Body, store.checks, err)
	}

	ready := httptest.NewRecorder()
	handler.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	var problem api.ProblemError
	if err := json.Unmarshal(ready.Body.Bytes(), &problem); err != nil || ready.Code != http.StatusServiceUnavailable ||
		problem.Code != string(domain.ErrCodeStorageError) || problem.RequestID == "" || store.checks != 1 {
		t.Fatalf("readiness returned %d %s with %d database checks (decode error %v)", ready.Code, ready.Body, store.checks, err)
	}
}

func TestBlobStoreOutageFailsReadinessOnly(t *testing.T) {
	blob := &unavailableHealthBlobStore{}
	kernel := core.NewKernel(core.KernelOptions{
		Store: readinessTestStore{}, DefaultPoolID: domain.NewPoolID(), DefaultBlobStore: blob,
	})
	handler := NewServer(ServerOptions{Kernel: kernel}).Handler()
	live := httptest.NewRecorder()
	handler.ServeHTTP(live, httptest.NewRequest(http.MethodGet, "/api/v1/health/live", nil))
	if live.Code != http.StatusOK || blob.checks != 0 {
		t.Fatalf("liveness returned %d %s with %d BlobStore checks", live.Code, live.Body, blob.checks)
	}
	ready := httptest.NewRecorder()
	handler.ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/api/v1/ready", nil))
	var problem api.ProblemError
	if err := json.Unmarshal(ready.Body.Bytes(), &problem); err != nil || ready.Code != http.StatusServiceUnavailable ||
		problem.Readiness == nil || problem.Readiness.Status != "not_ready" || blob.checks != 1 {
		t.Fatalf("readiness returned %d %s with %d BlobStore checks (decode error %v)", ready.Code, ready.Body, blob.checks, err)
	}
	checks := problem.Readiness.Checks
	if len(checks) != 2 || checks[0].Name != "postgres" || checks[0].Status != "ok" || checks[1].Name != "blob_store" || checks[1].Status != "error" {
		t.Fatalf("unexpected readiness checks: %+v", checks)
	}
}

func TestObservabilityStatusAndMetricsListeners(t *testing.T) {
	authSvc := auth.NewService(nil, "metrics-test-key", time.Hour)
	admin, _, err := authSvc.IssueSessionToken(domain.User{ID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	kernel := core.NewKernel(core.KernelOptions{Auth: authSvc})
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("console"), 0o600); err != nil {
		t.Fatal(err)
	}
	const scrapeToken = "metrics-secret"
	for _, tc := range []struct {
		name, mode, authMode string
		disabled, dedicated  bool
		token                string
	}{
		{name: "main public", mode: "main", authMode: "none"},
		{name: "main protected", mode: "main", authMode: "bearer_or_admin", token: scrapeToken},
		{name: "dedicated public", mode: "dedicated", authMode: "none", dedicated: true},
		{name: "dedicated protected", mode: "dedicated", authMode: "bearer", dedicated: true, token: scrapeToken},
		{name: "disabled", mode: "disabled", authMode: "none", disabled: true, dedicated: true, token: scrapeToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := NewServer(ServerOptions{Kernel: kernel, DisableMetrics: tc.disabled, DedicatedMetrics: tc.dedicated, MetricsAuthToken: tc.token, ConsoleDistDir: dist})
			get := func(handler http.Handler, path, authorization string, want int) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.Header.Set("Authorization", authorization)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != want {
					t.Fatalf("%s returned %d, want %d: %s", path, w.Code, want, w.Body)
				}
				return w
			}
			const statusPath = "/api/v1/observability/status"
			get(srv.Handler(), statusPath, "", http.StatusUnauthorized)
			w := get(srv.Handler(), statusPath, "Bearer "+admin, http.StatusOK)
			var status api.ObservabilityStatus
			wantPath := "/metrics"
			if tc.disabled {
				wantPath = ""
			}
			if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.MetricsEnabled != !tc.disabled ||
				status.MetricsMode != tc.mode || status.MetricsPath != wantPath || status.MetricsAuthMode != tc.authMode || strings.Contains(w.Body.String(), scrapeToken) {
				t.Fatalf("unexpected status: %s (decode error %v)", w.Body, err)
			}
			if tc.disabled || tc.dedicated {
				get(srv.Handler(), "/metrics", "", http.StatusNotFound)
				get(srv.Handler(), "/metrics", "Bearer "+scrapeToken, http.StatusNotFound)
			}
			dedicated := srv.DedicatedMetricsHandler()
			if (dedicated != nil) != (tc.dedicated && !tc.disabled) {
				t.Fatal("unexpected dedicated handler configuration")
			}
			if tc.disabled {
				return
			}
			metrics := srv.Handler()
			if dedicated != nil {
				metrics = dedicated
				get(metrics, "/api/v1/health/live", "", http.StatusNotFound)
			}
			credential := ""
			if tc.token != "" {
				denied := get(metrics, "/metrics", "", http.StatusUnauthorized)
				if denied.Header().Get("WWW-Authenticate") != `Bearer realm="Arka Metrics"` {
					t.Fatal("missing metrics bearer challenge")
				}
				get(metrics, "/metrics", "Bearer wrong-token", http.StatusUnauthorized)
				get(metrics, "/metrics", scrapeToken, http.StatusUnauthorized)
				adminStatus := http.StatusOK
				if tc.dedicated {
					adminStatus = http.StatusUnauthorized
				}
				get(metrics, "/metrics", "Bearer "+admin, adminStatus)
				credential = "Bearer " + tc.token
			}
			w = get(metrics, "/metrics", credential, http.StatusOK)
			if !strings.Contains(w.Body.String(), "arka_http_requests_total") {
				t.Fatalf("missing Prometheus metrics: %s", w.Body)
			}
		})
	}
}

func TestRuntimeVersionDoesNotChangeOpenAPI(t *testing.T) {
	previous := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = previous })
	baseline, err := NewServer(ServerOptions{}).OpenAPIJSON()
	if err != nil {
		t.Fatal(err)
	}
	buildinfo.Version = "1.0.0-rc.1"
	kernel := core.NewKernel(core.KernelOptions{
		Store: readinessTestStore{}, DefaultPoolID: domain.NewPoolID(), DefaultBlobStore: readinessTestBlobStore{},
	})
	srv := NewServer(ServerOptions{Kernel: kernel})
	injected, err := srv.OpenAPIJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(baseline, injected) {
		t.Fatal("runtime version changed the OpenAPI contract")
	}
	for _, path := range []string{"/api/v1/health", "/api/v1/health/live", "/api/v1/ready"} {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		var result struct{ Version string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || result.Version != buildinfo.Version {
			t.Errorf("%s returned %d %s (decode error %v)", path, w.Code, w.Body, err)
		}
	}
}

func TestOpenAPIContractInvariants(t *testing.T) {
	srv := NewServer(ServerOptions{})
	raw, err := srv.OpenAPIJSON()
	if err != nil {
		t.Fatalf("export openapi: %v", err)
	}

	// Ensure zero OpenAPI 3.0 legacy "nullable": true leakage.
	if strings.Contains(string(raw), `"nullable": true`) {
		t.Fatal("OpenAPI 3.1 spec must not contain legacy OpenAPI 3.0 nullable: true")
	}

	var doc struct {
		OpenAPI string                     `json:"openapi"`
		Paths   map[string]json.RawMessage `json:"paths"`
		Info    struct{ Version string }   `json:"info"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode openapi json: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") {
		t.Fatalf("expected OpenAPI 3.1.x, got %q", doc.OpenAPI)
	}
	if doc.Info.Version != "1.0.0" {
		t.Errorf("OpenAPI contract version = %q, want 1.0.0", doc.Info.Version)
	}
	if len(doc.Paths) < 20 {
		t.Fatalf("expected at least 20 registered /api/v1 paths, got %d", len(doc.Paths))
	}
	for p := range doc.Paths {
		if !strings.HasPrefix(p, "/api/v1/") {
			t.Errorf("non-v1 path leaked into OpenAPI spec: %s", p)
		}
	}
}
