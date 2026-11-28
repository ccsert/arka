package archtest

import (
	"bytes"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/compat/nexus3"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/httpapi"
)

func TestNexus3CompatibilityAllowlist(t *testing.T) {
	want := []nexus3.Route{
		{Method: "GET", Path: "/service/rest/v1/status"},
		{Method: "GET", Path: "/service/rest/v1/repositories"},
		{Method: "GET", Path: "/service/rest/v1/components"},
		{Method: "GET", Path: "/service/rest/v1/components/{id}"},
		{Method: "POST", Path: "/service/rest/v1/components"},
		{Method: "DELETE", Path: "/service/rest/v1/components/{id}"},
		{Method: "GET", Path: "/service/rest/v1/assets"},
		{Method: "GET", Path: "/service/rest/v1/assets/{id}"},
		{Method: "DELETE", Path: "/service/rest/v1/assets/{id}"},
		{Method: "GET", Path: "/service/rest/v1/search"},
		{Method: "GET", Path: "/service/rest/v1/search/assets"},
		{Method: "GET", Path: "/service/rest/v1/search/assets/download"},
	}
	got := nexus3.Routes()
	if len(got) > 12 || !reflect.DeepEqual(got, want) {
		t.Fatalf("Nexus routes outside ADR 0001 allowlist: %+v", got)
	}
}

func TestNexus3CompatibilityImportBoundaries(t *testing.T) {
	root := filepath.Clean("..")
	compat := "compat/nexus3"
	err := filepath.WalkDir(root, func(path string, ent fs.DirEntry, err error) error {
		if err != nil || ent.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		inCompat := strings.HasPrefix(filepath.ToSlash(rel), compat+"/")
		switch first {
		case "core", "store", "httpapi", "protocol", "formats":
		default:
			if !inCompat {
				return nil
			}
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			pkg := strings.Trim(imp.Path.Value, "`\"")
			if !inCompat && strings.HasPrefix(pkg, modulePrefix+"internal/"+compat) {
				t.Errorf("%s imports compat adapter %s", rel, pkg)
			}
			if inCompat && (strings.HasPrefix(pkg, modulePrefix+"internal/store") ||
				strings.HasPrefix(pkg, "github.com/jackc/pgx") || strings.HasPrefix(pkg, "database/sql")) {
				t.Errorf("%s bypasses core with data access import %s", rel, pkg)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNexus3CompatibilityMountAndOpenAPIIsolation(t *testing.T) {
	t.Setenv("ARKA_NEXUS3_COMPAT_ENABLED", "")
	t.Setenv("ARKA_STORAGE_DRIVER", "fs")
	cfg, err := config.Load()
	if err != nil || cfg.Nexus3CompatEnabled {
		t.Fatalf("default configuration must disable compatibility: enabled=%v err=%v", cfg.Nexus3CompatEnabled, err)
	}
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "index.html"), []byte("console fallback"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts := httpapi.ServerOptions{ConsoleDistDir: dist, CompatibilityPrefix: nexus3.Prefix}
	disabled := httpapi.NewServer(opts)
	for _, route := range nexus3.Routes() {
		r := httptest.NewRequest(route.Method, strings.ReplaceAll(route.Path, "{id}", "test"), nil)
		r.Header.Set("Authorization", "Invalid explicit credentials")
		w := httptest.NewRecorder()
		disabled.Handler().ServeHTTP(w, r)
		if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), "console fallback") {
			t.Errorf("disabled %s %s: %d %q", route.Method, route.Path, w.Code, w.Body.String())
		}
	}
	t.Setenv("ARKA_NEXUS3_COMPAT_ENABLED", "true")
	cfg, err = config.Load()
	if err != nil || !cfg.Nexus3CompatEnabled {
		t.Fatalf("explicit true must enable compatibility: enabled=%v err=%v", cfg.Nexus3CompatEnabled, err)
	}
	opts.CompatibilityHandler = nexus3.New(&core.Kernel{}, cfg.AuthSigningKey, cfg.MaxUploadBytes)
	opts.Nexus3CompatStatus.Enabled = true
	enabled := httpapi.NewServer(opts)
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", nexus3.Prefix + "status", 503},
		{"HEAD", nexus3.Prefix + "status", 404},
		{"POST", nexus3.Prefix + "status", 404},
		{"GET", nexus3.Prefix + "status/writable", 404},
		{"GET", nexus3.Prefix + "repositories/example", 404},
		{"GET", nexus3.Prefix + "assets/a/b", 404},
		{"GET", "/settings/example", 200},
	} {
		w := httptest.NewRecorder()
		enabled.Handler().ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code {
			t.Errorf("%s %s: %d want %d", tc.method, tc.path, w.Code, tc.code)
		}
	}
	before, err := disabled.OpenAPIJSON()
	if err != nil {
		t.Fatal(err)
	}
	after, err := enabled.OpenAPIJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) || bytes.Contains(after, []byte(nexus3.Prefix)) ||
		bytes.Contains(readFile(t, "../../api/openapi.json"), []byte(nexus3.Prefix)) {
		t.Fatal("Nexus paths must never appear in the management OpenAPI")
	}
}
