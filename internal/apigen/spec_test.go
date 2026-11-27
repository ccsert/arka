package apigen

import (
	"os"
	"strings"
	"testing"
)

func TestGenerateRejectsSchemaWithoutAPIStruct(t *testing.T) {
	spec, err := os.ReadFile("../../api/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	// Rename both the reference and the component, leaving pkg/api unchanged.
	mismatched := strings.ReplaceAll(string(spec), "HealthResponse", "RenamedHealthResponse")
	if _, err := Generate([]byte(mismatched), "../../pkg/api"); err == nil ||
		!strings.Contains(err.Error(), "RenamedHealthResponse") || !strings.Contains(err.Error(), "pkg/api") {
		t.Fatalf("schema mismatch error = %v", err)
	}
}
