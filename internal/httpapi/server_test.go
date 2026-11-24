package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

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
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode openapi json: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") {
		t.Fatalf("expected OpenAPI 3.1.x, got %q", doc.OpenAPI)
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
