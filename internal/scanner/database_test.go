package scanner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/scanner/wire"
)

func TestDatabaseReadinessAndMetrics(t *testing.T) {
	const expiredError = "the vulnerability database was built 6d ago (max allowed age is 5d)"
	const maxAge = 120 * time.Hour
	for _, tc := range []struct {
		name     string
		age      time.Duration
		grypeErr string
		state    databaseState
	}{
		{"ready", time.Hour, "", dbReady},
		{"expired", 144 * time.Hour, expiredError, dbExpired},
		{"missing", 0, "database does not exist", dbMissing},
		{"corrupt and old", 144 * time.Hour, expiredError + "\nbad db checksum", dbError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDatabaseTestServer(t, maxAge)
			built := time.Now().UTC().Truncate(time.Second).Add(-tc.age)
			valid := tc.grypeErr == ""
			db := wire.GrypeDB{Path: filepath.Join(s.cfg.DBDir, "vulnerability.db"), Error: tc.grypeErr, Valid: &valid}
			if tc.age > 0 {
				db.Schema, db.Built = "6.1.0", built
			}
			raw, err := json.Marshal(db)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.cfg.DBDir, "status.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			chain, err := s.tools.status(t.Context())
			if (err == nil) != valid {
				t.Fatalf("Grype status error = %v, want valid = %v", err, valid)
			}
			s.toolchain.Store(&chain)
			handler := s.Handler()
			health := checkScannerStatus(t, handler, wire.HealthPath, http.StatusOK)
			if health.Version != buildinfo.Current().Version {
				t.Errorf("health version = %q", health.Version)
			}
			readyCode := http.StatusServiceUnavailable
			if valid {
				readyCode = http.StatusOK
			}
			ready := checkScannerStatus(t, handler, wire.ReadyPath, readyCode)
			if ready.Ready != valid || ready.DBReady != valid {
				t.Errorf("readiness = %+v, want ready = %v", ready, valid)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
				t.Fatalf("metrics response = %d %v", w.Code, w.Header())
			}
			metric := readScannerMetrics(t, w.Body.String())
			wantReady := float64(0)
			if valid {
				wantReady = 1
			}
			if metric["arka_scanner_db_ready"] != wantReady || metric["arka_scanner_db_max_age_seconds"] != maxAge.Seconds() {
				t.Errorf("readiness or age limit disagrees with config: %+v", metric)
			}
			for _, state := range []databaseState{dbReady, dbExpired, dbMissing, dbError} {
				want := float64(0)
				if state == tc.state {
					want = 1
				}
				key := `arka_scanner_db_status{state="` + string(state) + `"}`
				if got, ok := metric[key]; !ok || got != want {
					t.Errorf("%s = %g (present = %v), want %g", key, got, ok, want)
				}
			}
			age, stamp := metric["arka_scanner_db_age_seconds"], metric["arka_scanner_db_built_at_timestamp_seconds"]
			switch tc.state {
			case dbReady:
				if stamp != float64(built.Unix()) || age < tc.age.Seconds() || age >= maxAge.Seconds() {
					t.Errorf("valid DB metrics = timestamp %g, age %g", stamp, age)
				}
			case dbExpired:
				if stamp != float64(built.Unix()) || age <= maxAge.Seconds() {
					t.Errorf("expired DB metrics = timestamp %g, age %g", stamp, age)
				}
			default:
				if stamp != 0 || age != -1 {
					t.Errorf("unavailable DB metrics = timestamp %g, age %g", stamp, age)
				}
			}
		})
	}
}

func TestDatabaseExpiresBetweenPolls(t *testing.T) {
	now := time.Now()
	s := &Server{cfg: Config{DBValidateAge: true, DBMaxAge: time.Hour}}
	s.toolchain.Store(&toolchainStatus{Toolchain: wire.Toolchain{DBBuiltAt: now}, dbState: dbReady})
	if chain := s.currentToolchain(now.Add(time.Hour)); !chain.DBReady || chain.dbState != dbReady {
		t.Fatalf("DB at age limit = %+v", chain)
	}
	if chain := s.currentToolchain(now.Add(time.Hour + time.Second)); chain.DBReady || chain.dbState != dbExpired {
		t.Fatalf("DB past age limit = %+v", chain)
	}
	s.cfg.DBValidateAge = false
	if chain := s.currentToolchain(now.Add(2 * time.Hour)); !chain.DBReady || chain.dbState != dbReady {
		t.Fatalf("DB with age validation disabled = %+v", chain)
	}
}

func TestDatabaseAgeConfiguration(t *testing.T) {
	t.Setenv("ARKA_SCANNER_TOKEN", "test-config-token")
	t.Setenv("GRYPE_DB_VALIDATE_AGE", "")
	t.Setenv("GRYPE_DB_MAX_ALLOWED_BUILT_AGE", "")
	cfg, err := LoadConfig()
	if err != nil || !cfg.DBValidateAge || cfg.DBMaxAge != 120*time.Hour {
		t.Fatalf("DB age defaults = %v, %v, err = %v", cfg.DBValidateAge, cfg.DBMaxAge, err)
	}
	t.Setenv("GRYPE_DB_VALIDATE_AGE", "false")
	t.Setenv("GRYPE_DB_MAX_ALLOWED_BUILT_AGE", "48h")
	cfg, err = LoadConfig()
	if err != nil || cfg.DBValidateAge || cfg.DBMaxAge != 48*time.Hour {
		t.Fatalf("DB age overrides = %v, %v, err = %v", cfg.DBValidateAge, cfg.DBMaxAge, err)
	}
}

func newDatabaseTestServer(t *testing.T, maxAge time.Duration) *Server {
	t.Helper()
	dir := t.TempDir()
	tool := filepath.Join(dir, "mock-scanner-tool")
	const script = `#!/bin/sh
if [ "$1" = version ]; then
  printf '%s\n' '{"version":"test"}'
  exit 0
fi
if [ "$1" = db ] && [ "$2" = status ]; then
  cat "$GRYPE_DB_CACHE_DIR/status.json"
  grep -q '"valid":true' "$GRYPE_DB_CACHE_DIR/status.json"
  exit $?
fi
exit 2
`
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "import.json"), []byte(`{"digest":"sha256:test"}`), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{
		Token: "database-test-token", WorkDir: filepath.Join(dir, "work"), DBDir: dir, Syft: tool, Grype: tool,
		DBValidateAge: true, DBMaxAge: maxAge, MaxConcurrent: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func checkScannerStatus(t *testing.T, handler http.Handler, path string, code int) wire.Status {
	t.Helper()
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	var st wire.Status
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != code {
		t.Fatalf("%s = %d %s (decode error %v), want %d", path, w.Code, w.Body, err, code)
	}
	return st
}

func readScannerMetrics(t *testing.T, body string) map[string]float64 {
	t.Helper()
	values := make(map[string]float64)
	for line := range strings.SplitSeq(body, "\n") {
		if !strings.HasPrefix(line, "arka_scanner_db_") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("invalid metric sample %q", line)
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			t.Fatalf("invalid metric sample %q: %v", line, err)
		}
		values[fields[0]] = value
	}
	for _, name := range []string{"ready", "built_at_timestamp_seconds", "age_seconds", "max_age_seconds", "status"} {
		if !strings.Contains(body, "# TYPE arka_scanner_db_"+name+" gauge\n") {
			t.Errorf("missing gauge declaration for %s", name)
		}
	}
	return values
}
