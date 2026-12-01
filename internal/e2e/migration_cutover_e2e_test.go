package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

type cutoverNexusFixture struct {
	mu          sync.Mutex
	assets      map[string]string
	attempts    map[string]int
	fail        bool
	legacy      bool
	writePolicy string
}

func (n *cutoverNexusFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/service/rest/v1/repositories":
		_, _ = w.Write([]byte(`[{"name":"legacy","format":"raw","type":"hosted"},{"name":"legacy-proxy","format":"raw","type":"proxy"}]`))
	case "/service/rest/v1/repositorySettings":
		_, _ = w.Write([]byte(`[]`))
	case "/service/rest/v1/repositories/legacy":
		_, _ = w.Write([]byte(`{"name":"legacy","format":"raw","type":"hosted","online":true,"attributes":{"storage":{"writePolicy":"` + n.writePolicy + `"}}}`))
	case "/service/rest/v1/repositories/legacy-proxy", "/service/rest/v1/repositories/raw/proxy/legacy-proxy":
		_, _ = w.Write([]byte(`{"name":"legacy-proxy","format":"raw","type":"proxy","online":true,"routingRuleName":"private-paths","proxy":{"remoteUrl":"https://packages.example.test/raw/"}}`))
	case "/service/rest/v1/routing-rules":
		_, _ = w.Write([]byte(`[{"name":"private-paths","description":"Keep private paths local","mode":"BLOCK","matchers":["/private/.*"]}]`))
	case "/service/rest/v1/security/user-sources":
		_, _ = w.Write([]byte(`[{"id":"default","name":"Local"}]`))
	case "/service/rest/v1/security/realms/active":
		_, _ = w.Write([]byte(`["NexusAuthenticatingRealm","NexusAuthorizingRealm"]`))
	case "/service/rest/v1/security/anonymous":
		_, _ = w.Write([]byte(`{"enabled":false,"userId":"anonymous","realmName":"NexusAuthorizingRealm"}`))
	case "/service/rest/v1/security/users":
		if r.URL.Query().Get("source") != "default" {
			http.Error(w, "wrong user source", 400)
			return
		}
		_, _ = w.Write([]byte(`[{"userId":"alice","firstName":"Alice","emailAddress":"alice@example.test","source":"default","status":"active","roles":["read-content","old-private"]}]`))
	case "/service/rest/v1/security/roles":
		_, _ = w.Write([]byte(`[{"id":"read-content","source":"default","roles":["content-leaf"],"privileges":[]},{"id":"content-leaf","roles":[],"privileges":["public-reader"]},{"id":"old-private","privileges":["private-reader"],"roles":[]}]`))
	case "/service/rest/v1/security/privileges":
		_, _ = w.Write([]byte(`[{"name":"public-reader","type":"repository-content-selector","format":"raw","repository":"legacy","contentSelector":"public","actions":["browse","read"]},{"name":"private-reader","type":"repository-content-selector","format":"raw","repository":"legacy","contentSelector":"private","actions":["browse","read"]}]`))
	case "/service/rest/v1/security/content-selectors":
		if n.legacy {
			_, _ = w.Write([]byte(`[{"name":"public","type":"csel","expression":"format == 'raw' and path =^ '/public/'"},{"name":"private","type":"jexl","expression":"path.startsWith('/private/')"}]`))
		} else {
			_, _ = w.Write([]byte(`[{"name":"public","type":"csel","expression":"format == 'raw' and path =^ '/public/'"},{"name":"private","type":"csel","expression":"path =^ '/private/'"}]`))
		}
	case "/service/rest/v1/assets":
		type asset struct {
			Path         string            `json:"path"`
			DownloadURL  string            `json:"downloadUrl"`
			FileSize     int               `json:"fileSize"`
			Checksum     map[string]string `json:"checksum"`
			LastModified string            `json:"lastModified"`
		}
		items := []asset{}
		if r.URL.Query().Get("repository") == "legacy" {
			for _, path := range []string{"public/a.txt", "public/b.txt", "private/c.txt", "other/d.txt", "public/new.txt"} {
				if body, found := n.assets[path]; found {
					items = append(items, asset{path, "http://" + r.Host + "/download/" + path, len(body), map[string]string{"sha256": sha256Hex([]byte(body))}, "2026-11-27T00:00:00Z"})
				}
			}
		}
		_ = json.NewEncoder(w).Encode(struct {
			Items             []asset `json:"items"`
			ContinuationToken *string `json:"continuationToken"`
		}{Items: items})
	default:
		path, ok := strings.CutPrefix(r.URL.Path, "/download/")
		body, found := n.assets[path]
		if !ok || !found {
			http.NotFound(w, r)
			return
		}
		n.attempts[path]++
		if n.fail && path == "public/b.txt" {
			http.Error(w, "temporary", http.StatusBadGateway)
			return
		}
		if n.fail && path == "private/c.txt" {
			body = "corrupt"
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte(body))
	}
}

func TestLivePostgresNexusCutoverRetryIncrementalGovernance(t *testing.T) {
	f := newV10Fixture(t, "arka-e2e-m3-cutover", raw.New())
	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	migrations := spi.NewMigrationSourceRegistry()
	migrations.MustRegister(nexus3.New())
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("s3", s3store.Factory)
	f.kernel = core.NewKernel(core.KernelOptions{Store: f.store, Formats: formats, MigrationDrivers: migrations, JobEnqueuer: f.store,
		Auth: f.auth, BlobStores: blobs, DefaultPoolID: f.pool.ID, DefaultBlobStore: f.blob})
	f.kernel.ConfigureStoredEgress(f.store)
	worker := jobs.NewWorker(jobs.Options{Store: f.store, Repositories: f.kernel, PollInterval: 20 * time.Millisecond})
	worker.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mustV10(t, worker.Shutdown(ctx))
		mustV10(t, f.kernel.Shutdown(ctx))
	})
	n := &cutoverNexusFixture{assets: map[string]string{"public/a.txt": "apple", "public/b.txt": "banana", "private/c.txt": "cherry", "other/d.txt": "durian"},
		attempts: map[string]int{}, fail: true, legacy: true, writePolicy: "ALLOW_ONCE"}
	server := httptest.NewServer(n)
	t.Cleanup(server.Close)
	for _, body := range []string{"apple", "banana", "cherry", "durian", "new payload", "target drift", "corrupt"} {
		f.cleanupBlobs(t, []byte(body))
	}
	c := f.server(t)
	ctx := f.ctx
	binary := filepath.Join(t.TempDir(), "arkactl")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/arkactl")
	build.Dir = "../.."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build arkactl: %v\n%s", err, output)
	}
	source, err := c.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{Name: "m3-nexus", Driver: "nexus3", BaseURL: server.URL})
	mustV10(t, err)
	target, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "new-target", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	job, err := c.StartMigrationJob(ctx, api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: "legacy", TargetRepoID: target.ID, Cutover: true})
	mustV10(t, err)
	completed := func() api.MigrationJob {
		t.Helper()
		j := waitForMigrationJob(t, ctx, c, job.ID)
		if j.Status != "completed" {
			t.Fatalf("cutover did not complete: %+v", j)
		}
		return j
	}
	if j := completed(); j.ImportedCount != 2 || j.FailedCount != 2 {
		t.Fatalf("unexpected initial pass: %+v", j)
	}
	checkCutoverCLI(t, ctx, binary, c, job.ID, "blocked", 1)
	recon := cutoverReconciliation(t, ctx, c, job.ID)
	initialWatermark := recon.Watermark
	if initialWatermark == nil || recon.FailedTotal != 2 || recon.VerifiedAt != nil {
		t.Fatalf("unexpected initial report: %+v", recon)
	}
	csel := reconciliationItem(t, recon, "content_selector", "private")
	if csel.Status != "manual_required" || !strings.Contains(csel.Expression, "startsWith") {
		t.Fatalf("missing CSEL/JEXL diagnostics: %+v", csel)
	}
	if item := reconciliationItem(t, recon, "content_selector", "public"); item.Status != "succeeded" {
		t.Fatalf("portable selector: %+v", item)
	}
	if item := reconciliationItem(t, recon, "asset", "private/c.txt"); item.Status != "failed" || !strings.Contains(item.Reason, "sha256") || item.SourceModifiedAt == nil {
		t.Fatalf("checksum failure: %+v", item)
	}
	n.mu.Lock()
	n.fail = false
	n.mu.Unlock()
	_, err = c.RetryFailedMigrationItems(ctx, job.ID, api.RetryFailedMigrationRequest{Kind: "asset", Repository: "legacy", ItemIDs: []string{"public/a.txt", "public/b.txt"}})
	mustV10(t, err)
	if j := completed(); j.TotalDiscovered != 1 || j.ImportedCount != 1 {
		t.Fatalf("targeted retry: %+v", j)
	}
	recon = cutoverReconciliation(t, ctx, c, job.ID)
	if recon.FailedTotal != 1 || reconciliationItem(t, recon, "asset", "public/b.txt").RetryCount != 1 ||
		reconciliationItem(t, recon, "asset", "public/a.txt").RetryCount != 0 ||
		reconciliationItem(t, recon, "asset", "private/c.txt").RetryCount != 0 || !recon.Watermark.Equal(*initialWatermark) {
		t.Fatalf("targeted retry changed unrelated rows or watermark: %+v", recon)
	}
	_, err = c.RetryFailedMigrationItems(ctx, job.ID, api.RetryFailedMigrationRequest{})
	mustV10(t, err)
	if j := completed(); j.TotalDiscovered != 1 || j.ImportedCount != 1 {
		t.Fatalf("second targeted retry: %+v", j)
	}
	checkCutoverCLI(t, ctx, binary, c, job.ID, "manual_required", 1)
	n.mu.Lock()
	if n.attempts["public/a.txt"] != 1 || n.attempts["public/b.txt"] != 2 || n.attempts["private/c.txt"] != 2 || n.attempts["other/d.txt"] != 1 {
		t.Errorf("retry downloads: %v", n.attempts)
	}
	n.mu.Unlock()
	user, err := f.store.GetUserByUsername(ctx, "alice")
	mustV10(t, err)
	password := "test-password-for-migrated-alice"
	_, err = c.UpdateUser(ctx, user.ID.String(), api.UpdateUserRequest{Password: &password})
	mustV10(t, err)
	checkCutoverPath(t, ctx, c, target.Name, "alice", password, "public/a.txt", http.StatusOK)
	checkCutoverPath(t, ctx, c, target.Name, "alice", password, "private/c.txt", http.StatusForbidden)
	checkCutoverPath(t, ctx, c, target.Name, "alice", password, "other/d.txt", http.StatusForbidden)

	n.mu.Lock()
	n.legacy = false
	n.mu.Unlock()
	wrongWatermark := initialWatermark.Add(time.Hour)
	if _, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{Since: &wrongWatermark}); err == nil {
		t.Fatal("future since accepted")
	}
	_, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{Since: initialWatermark})
	mustV10(t, err)
	if j := completed(); j.ImportedCount != 0 || j.BytesTransferred != 0 || j.SkippedCount != 4 {
		t.Fatalf("unchanged incremental pass: %+v", j)
	}
	recon = cutoverReconciliation(t, ctx, c, job.ID)
	if !recon.Watermark.After(*initialWatermark) || recon.VerifiedAt == nil ||
		reconciliationItem(t, recon, "asset", "private/c.txt").RetryCount != 1 {
		t.Fatalf("incremental checkpoint or retry history: %+v", recon)
	}
	checkCutoverCLI(t, ctx, binary, c, job.ID, "verified", 0)
	checkCutoverPath(t, ctx, c, target.Name, "alice", password, "private/c.txt", http.StatusOK)
	checkCutoverPath(t, ctx, c, target.Name, "alice", password, "other/d.txt", http.StatusForbidden)
	repo, err := c.GetRepository(ctx, target.ID)
	mustV10(t, err)
	if repo.WritePolicy != "allow_once" {
		t.Fatalf("Nexus write policy not applied: %+v", repo)
	}

	n.mu.Lock()
	n.assets["public/new.txt"] = "new payload"
	n.mu.Unlock()
	_, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{Since: recon.Watermark})
	mustV10(t, err)
	if j := completed(); j.ImportedCount != 1 || j.BytesTransferred != 11 {
		t.Fatalf("new-item incremental pass: %+v", j)
	}
	n.mu.Lock()
	if len(n.attempts) != 5 || n.attempts["public/new.txt"] != 1 || n.attempts["public/a.txt"] != 1 || n.attempts["private/c.txt"] != 2 {
		t.Errorf("incremental byte downloads: %v", n.attempts)
	}
	n.mu.Unlock()

	proxy, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "new-proxy", Format: "raw", Type: "proxy",
		Upstream: &api.UpstreamConfigInput{URL: "https://packages.example.test/raw/"}})
	mustV10(t, err)
	second, err := c.StartMigrationJob(ctx, api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: "legacy-proxy", TargetRepoID: proxy.ID, Cutover: true})
	mustV10(t, err)
	if j := waitForMigrationJob(t, ctx, c, second.ID); j.Status != "completed" {
		t.Fatalf("proxy cutover: %+v", j)
	}
	sourceWide := true
	report, err := c.GetMigrationCutoverReadiness(ctx, job.ID, &client.GetMigrationCutoverReadinessParams{SourceWide: &sourceWide})
	mustV10(t, err)
	if report.Verified != 2 || report.Total != 2 || report.Watermark == nil {
		t.Fatalf("source-wide cutover report: %+v", report)
	}
	proxyID, err := domain.ParseRepoID(proxy.ID)
	mustV10(t, err)
	if err = f.kernel.EvaluateProxyPath(ctx, proxyID, "private/file"); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("proxy routing did not block: %v", err)
	}
	if err = f.kernel.EvaluateProxyPath(core.WithRoutingQuery(ctx, "key=%20"), proxyID, "private/file"); !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("proxy routing did not block after query decoding: %v", err)
	}
	mustV10(t, f.kernel.EvaluateProxyPath(ctx, proxyID, "public/file"))

	mustV10(t, c.UploadAsset(ctx, target.Name, "outside.txt", strings.NewReader("target drift"), "application/octet-stream"))
	checkCutoverCLI(t, ctx, binary, c, job.ID, "blocked", 1)
	report, err = c.GetMigrationCutoverReadiness(ctx, job.ID, &client.GetMigrationCutoverReadinessParams{SourceWide: &sourceWide})
	mustV10(t, err)
	if report.Verified != 1 || report.Blocked != 1 || !strings.Contains(report.Items[0].Blockers[0].ItemID, "target_drift") {
		t.Fatalf("target drift report: %+v", report)
	}
	_, err = client.New(c.BaseURL, "").GetMigrationCutoverReadiness(ctx, job.ID, nil)
	var problem *client.APIError
	if !errors.As(err, &problem) || problem.Status != 401 || problem.RequestID == "" {
		t.Fatalf("anonymous readiness response: %v", err)
	}

	targetID, err := domain.ParseRepoID(target.ID)
	mustV10(t, err)
	mustV10(t, f.store.DeleteAssetByPath(ctx, targetID, "outside.txt"))
	n.mu.Lock()
	n.writePolicy = "ALLOW"
	n.mu.Unlock()
	_, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{})
	mustV10(t, err)
	completed()
	if item := reconciliationItem(t, cutoverReconciliation(t, ctx, c, job.ID), "repository_config", "write_policy"); item.Status != "blocked" {
		t.Fatalf("write policy conflict was not recorded: %+v", item)
	}
	n.mu.Lock()
	n.writePolicy = "DENY"
	n.mu.Unlock()
	_, err = c.SyncMigrationCutover(ctx, job.ID, api.MigrationSyncRequest{})
	mustV10(t, err)
	completed()
	repo, err = c.GetRepository(ctx, target.ID)
	mustV10(t, err)
	if repo.WritePolicy != "deny" {
		t.Fatalf("Nexus DENY policy not applied: %+v", repo)
	}
	checkCutoverCLI(t, ctx, binary, c, job.ID, "verified", 0)
	if err = c.UploadAsset(ctx, target.Name, "denied.txt", strings.NewReader("denied"), "application/octet-stream"); err == nil {
		t.Fatal("target accepted a native upload after DENY cutover")
	}
}

func cutoverReconciliation(t *testing.T, ctx context.Context, c *client.Client, id string) api.MigrationReconciliationResponse {
	t.Helper()
	out, err := c.GetMigrationReconciliation(ctx, id, nil)
	mustV10(t, err)
	return out
}
func reconciliationItem(t *testing.T, out api.MigrationReconciliationResponse, kind, key string) api.MigrationReconciliationItem {
	t.Helper()
	for _, i := range out.Items {
		if i.Kind == kind && i.ItemID == key {
			return i
		}
	}
	t.Fatalf("no %s item %q in %+v", kind, key, out)
	return api.MigrationReconciliationItem{}
}
func checkCutoverPath(t *testing.T, ctx context.Context, c *client.Client, repo, user, password, path string, status int) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/repository/"+repo+"/"+path, nil)
	mustV10(t, err)
	req.SetBasicAuth(user, password)
	resp, err := http.DefaultClient.Do(req)
	mustV10(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("GET %s: status %d, want %d", path, resp.StatusCode, status)
	}
}
func checkCutoverCLI(t *testing.T, ctx context.Context, binary string, c *client.Client, id, status string, exit int) {
	t.Helper()
	cmd := exec.CommandContext(ctx, binary, "--url", c.BaseURL, "--token", c.Token, "--json", "migration", "cutover-check", id)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var failed *exec.ExitError
		if !errors.As(err, &failed) || failed.ExitCode() != exit {
			t.Fatalf("arkactl exit: %v / %s", err, stderr.String())
		}
	} else if exit != 0 {
		t.Fatalf("arkactl succeeded, expected exit code %d", exit)
	}
	var report api.MigrationCutoverReadinessResponse
	mustV10(t, json.Unmarshal(out, &report))
	if len(report.Items) != 1 || report.Items[0].Status != status {
		t.Fatalf("CLI readiness: %s", out)
	}
}
