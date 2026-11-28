package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type readinessTestStore struct{ spi.Store }

func (readinessTestStore) Health(context.Context) error { return nil }

type readinessTestBlobStore struct{ spi.BlobStore }

func (readinessTestBlobStore) Health(context.Context) error { return nil }
func (readinessTestBlobStore) Driver() string               { return "test" }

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
	for _, path := range []string{"/api/v1/health", "/api/v1/ready"} {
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
