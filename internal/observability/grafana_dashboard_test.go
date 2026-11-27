package observability

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestGrafanaDashboardUsesExportedMetrics(t *testing.T) {
	type datasource struct{ Type, UID string }
	var dashboard struct {
		Title         string
		SchemaVersion int
		Templating    struct {
			List []struct{ Name, Type, Query string }
		}
		Panels []struct {
			ID          int
			Title, Type string
			Datasource  datasource
			Targets     []struct{ RefID, Expr string }
		}
	}
	raw, err := os.ReadFile("../../deploy/grafana/arka-dashboard.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &dashboard); err != nil {
		t.Fatal(err)
	}
	const dsName = "DS_PROMETHEUS"
	if dashboard.Title == "" || dashboard.SchemaVersion < 39 || len(dashboard.Panels) == 0 {
		t.Fatal("expected a titled Grafana dashboard with panels")
	}
	var hasPrometheus bool
	for _, v := range dashboard.Templating.List {
		hasPrometheus = hasPrometheus || v.Name == dsName && v.Type == "datasource" && v.Query == "prometheus"
	}
	if !hasPrometheus {
		t.Fatal("missing Prometheus datasource selector")
	}

	m := NewMetrics()
	m.SetStorageScraper(func(context.Context) (StorageSnapshot, error) {
		return StorageSnapshot{RepoStats: []RepoStorageMetric{{Name: "demo", Format: "demo", Type: "proxy"}}}, nil
	})
	m.SetJobQueueScraper(func(context.Context) (int64, int64, error) { return 3, 1, nil })
	m.ObserveJobAttempt(domain.JobKindVulnerabilityScan, nil, time.Second)
	m.ObserveHTTPRequest("protocol", "demo", "proxy", "GET", 200, time.Second)
	m.RecordProxyCache("demo", "hit")
	m.ObserveProxyUpstream("demo", 500, time.Second)
	m.ObserveBlobOp("s3", "get", nil, time.Second)
	m.RecordPresignRedirect("demo")

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	metricTypes := regexp.MustCompile(`(?m)^# TYPE (\w+) (\w+)$`)
	exported := make(map[string]bool)
	for _, match := range metricTypes.FindAllStringSubmatch(rec.Body.String(), -1) {
		exported[match[1]] = true
		if match[2] == "histogram" {
			for _, suffix := range []string{"_bucket", "_sum", "_count"} {
				exported[match[1]+suffix] = true
			}
		}
	}
	samples := make(map[string]bool)
	expositionSamples := regexp.MustCompile(`(?m)^([A-Za-z_:][A-Za-z_0-9:]*)[ {]`)
	for _, match := range expositionSamples.FindAllStringSubmatch(rec.Body.String(), -1) {
		samples[match[1]] = true
	}
	metricNames := regexp.MustCompile(`\b(?:arka_|go_|process_)\w+\b`)
	panels := make(map[int]bool)
	for _, p := range dashboard.Panels {
		if p.ID <= 0 || panels[p.ID] || p.Title == "" || p.Type == "" || len(p.Targets) == 0 {
			t.Errorf("invalid panel %d (%q)", p.ID, p.Title)
		}
		panels[p.ID] = true
		if p.Datasource != (datasource{Type: "prometheus", UID: "${" + dsName + "}"}) {
			t.Errorf("%s has the wrong datasource: %+v", p.Title, p.Datasource)
		}
		for _, q := range p.Targets {
			names := metricNames.FindAllString(q.Expr, -1)
			if q.RefID == "" || strings.TrimSpace(q.Expr) == "" || len(names) == 0 {
				t.Errorf("%s has an invalid query: %+v", p.Title, q)
			}
			for _, name := range names {
				if !exported[name] {
					t.Errorf("%s references unexported metric %q", p.Title, name)
				} else if !samples[name] && (name != "process_resident_memory_bytes" || runtime.GOOS == "linux") {
					t.Errorf("%s has no sample for %q in the test scrape", p.Title, name)
				}
			}
		}
	}
}
