package e2e

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
)

func requireProxyResponse(t *testing.T, base, repo, path string, status int, body string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+"/repository/"+repo+"/"+path, nil)
	mustV10(t, err)
	resp, err := http.DefaultClient.Do(r)
	mustV10(t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	mustV10(t, err)
	if resp.StatusCode != status || body != "" && string(raw) != body {
		t.Fatalf("%s/%s: got %d %q, want %d %q", repo, path, resp.StatusCode, raw, status, body)
	}
}

func TestLiveStoredEgressModesAndOfflineRaw(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	admin := f.server(t)
	ctx := f.ctx
	direct, inherited, custom := f.namespace+" direct", f.namespace+" inherited", f.namespace+" custom"
	f.cleanupBlobs(t, []byte(direct), []byte(inherited), []byte(custom))
	var originCalls, proxyCalls atomic.Int64
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		originCalls.Add(1)
		_, _ = io.WriteString(w, direct)
	}))
	defer origin.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyCalls.Add(1)
		if r.URL.Scheme != "http" || r.Header.Get("Proxy-Authorization") != "Basic c3ZjOnNlY3JldA==" {
			t.Error("expected a forward-proxy request with system credentials")
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		_, _ = io.WriteString(w, inherited)
	}))
	defer proxy.Close()
	repoProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("system credentials reached the repository proxy")
		}
		_, _ = io.WriteString(w, custom)
	}))
	defer repoProxy.Close()
	settings := api.UpdateOutboundProxyRequest{
		OutboundProxyConfig: api.OutboundProxyConfig{URL: proxy.URL, Username: "svc"},
		Password:            new("secret"),
	}
	_, err := admin.UpdateOutboundProxy(ctx, settings)
	mustV10(t, err)
	repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "governed", Type: "proxy", Format: "raw", AnonymousRead: true,
		Upstream: &api.UpstreamConfigInput{URL: origin.URL, ProxyURL: &repoProxy.URL, CacheTTLSeconds: 1},
		ProxyPolicy: &api.ProxyPolicy{
			OutboundProxyMode:    "inherit",
			AllowedRedirectHosts: []string{"*"},
		},
	})
	mustV10(t, err)
	requireProxyResponse(t, admin.BaseURL, repo.Name, "via-system", 200, inherited)

	settings.Password = nil
	settings.BypassHosts = []string{"*"}
	_, err = admin.UpdateOutboundProxy(ctx, settings)
	expectArkaStatus(t, err, http.StatusBadRequest)
	settings.BypassHosts = []string{"127.0.0.1"}
	_, err = admin.UpdateOutboundProxy(ctx, settings)
	mustV10(t, err)
	requireProxyResponse(t, admin.BaseURL, repo.Name, "bypass-system", 200, direct)

	for _, tc := range []struct{ mode, content string }{{"repo", custom}, {"direct", direct}} {
		_, err := admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{OutboundProxyMode: &tc.mode}})
		mustV10(t, err)
		requireProxyResponse(t, admin.BaseURL, repo.Name, tc.mode, 200, tc.content)
	}
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	_, err = f.store.Pool().Exec(ctx, "UPDATE assets SET cached_at=statement_timestamp()-interval '1 day' WHERE repo_id=$1", id)
	mustV10(t, err)
	_, err = admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{OutboundBlocked: new(true)}})
	mustV10(t, err)
	requireProxyResponse(t, admin.BaseURL, repo.Name, "direct", 200, direct)
	requireProxyResponse(t, admin.BaseURL, repo.Name, "cold", 503, "")
	if originCalls.Load() != 2 || proxyCalls.Load() != 1 {
		t.Fatalf("unexpected outbound requests: origin=%d system=%d", originCalls.Load(), proxyCalls.Load())
	}
}

func TestLiveProxyReleaseAgeAfterRestartAndOriginChange(t *testing.T) {
	const bucket = "arka-v10-test"
	drivers := []spi.FormatDriver{maven.New(), pypi.New(), golang.New()}
	f := newV10Fixture(t, bucket, drivers...)
	admin := f.server(t)
	ctx := f.ctx
	const jar = "com/example/pkg/1.0.0/pkg-1.0.0.jar"
	const pom = "com/example/pkg/1.0.0/pkg-1.0.0.pom"
	const wheel = "pkg-1.0.0-py3-none-any.whl"
	const module = "example.org/pkg/@v/v1.0.0"
	now := time.Now().UTC().Truncate(time.Second)
	mature, recent := now.Add(-24*time.Hour), now.Add(-time.Minute)
	var calls atomic.Int64
	blob := "file " + f.namespace
	// Keep the mutable metadata distinct between fixtures that share the RustFS bucket.
	goInfo := func(stamp time.Time) string {
		return fmt.Sprintf(`{"Version":"v1.0.0","Time":%q,"fixture":%q}`, stamp.Format(time.RFC3339), f.namespace)
	}
	pythonIndex := func(stamp time.Time) string {
		return fmt.Sprintf(`{"files":[{"filename":%q,"url":%q,"upload-time":%q}]}`, wheel, "../../files/"+wheel+"?fixture="+f.namespace, stamp.Format(time.RFC3339))
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		stamp := mature
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 3)
		if len(parts) != 3 {
			w.WriteHeader(404)
			return
		}
		if parts[0] == "recent" {
			stamp = recent
		}
		switch parts[1] + "/" + parts[2] {
		case "maven/" + pom:
			w.Header().Set("Last-Modified", stamp.Format(http.TimeFormat))
			w.WriteHeader(200)
		case "pypi/private/pkg/":
			_, _ = io.WriteString(w, pythonIndex(stamp))
		case "go/" + module + ".info":
			_, _ = io.WriteString(w, goInfo(stamp))
		case "maven/" + jar, "pypi/files/" + wheel, "go/" + module + ".mod":
			_, _ = io.WriteString(w, blob)
		default:
			t.Error("unexpected upstream route", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer origin.Close()
	tests := []struct {
		format, path, index string
		repo                api.Repository
	}{
		{format: "maven", path: jar},
		{format: "pypi", path: "packages/pkg/upstream/" + wheel, index: "private"},
		{format: "go", path: module + ".mod"},
	}
	// Track all fixture blobs, including converted PyPI index bytes, through the rows written by each request.
	t.Cleanup(func() {
		rows, err := f.store.Pool().Query(ctx, "SELECT sha256 FROM blobs")
		mustV10(t, err)
		defer rows.Close()
		for rows.Next() {
			var digest string
			mustV10(t, rows.Scan(&digest))
			mustV10(t, f.blob.Delete(f.ctx, digest))
		}
		mustV10(t, rows.Err())
	})
	for i := range tests {
		tc := &tests[i]
		var err error
		tc.repo, err = admin.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: tc.format, Type: "proxy", Format: tc.format, AnonymousRead: true,
			Upstream:    &api.UpstreamConfigInput{URL: origin.URL + "/mature/" + tc.format},
			ProxyPolicy: &api.ProxyPolicy{MinimumReleaseAgeMinutes: 60, RemoteIndexPath: tc.index},
		})
		mustV10(t, err)
		requireProxyResponse(t, admin.BaseURL, tc.repo.Name, tc.path, 200, blob)
		var records int
		mustV10(t, f.store.Pool().QueryRow(ctx, "SELECT count(*) FROM release_age_evidence WHERE repo_id=$1", tc.repo.ID).Scan(&records))
		if records != 1 {
			t.Fatalf("%s evidence rows = %d", tc.format, records)
		}
		_, err = admin.UpdateRepository(ctx, tc.repo.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{OutboundBlocked: new(true)}})
		mustV10(t, err)
	}

	isolated, err := url.Parse(os.Getenv("ARKA_E2E_DATABASE_URL"))
	mustV10(t, err)
	query := isolated.Query()
	query.Set("search_path", f.namespace)
	isolated.RawQuery = query.Encode()
	peer, err := postgres.Open(ctx, isolated.String())
	mustV10(t, err)
	t.Cleanup(peer.Close)
	mustV10(t, f.kernel.Shutdown(ctx))
	restarted := newV10Kernel(t, ctx, peer, v10S3Config(bucket), maven.New(), pypi.New(), golang.New())
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: restarted.kernel}).Handler())
	defer server.Close()
	before := calls.Load()
	for _, tc := range tests {
		requireProxyResponse(t, server.URL, tc.repo.Name, tc.path, 200, blob)
	}
	if calls.Load() != before {
		t.Fatal("offline restart contacted upstream")
	}
	for _, tc := range tests {
		_, err := admin.UpdateRepository(ctx, tc.repo.ID, api.UpdateRepositoryRequest{
			Upstream:    &api.UpstreamConfigInput{URL: origin.URL + "/recent/" + tc.format},
			ProxyPolicy: &api.ProxyPolicyPatch{OutboundBlocked: new(false)},
		})
		mustV10(t, err)
		requireProxyResponse(t, server.URL, tc.repo.Name, tc.path, 403, "")
	}
}
