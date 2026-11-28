package e2e

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	scannerclient "github.com/ccsert/arka/internal/scanner/client"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

const sidecarFixtureToken = "arka-e2e-scanner-token"

func TestLivePostgresRustFSScannerSidecar(t *testing.T) {
	dbDir := os.Getenv("ARKA_SCANNER_E2E_DB_DIR")
	if dbDir == "" || os.Getenv("ARKA_E2E_DATABASE_URL") == "" || os.Getenv("ARKA_TEST_S3_ENDPOINT") == "" {
		t.Skip("requires isolated PostgreSQL and RustFS plus ARKA_SCANNER_E2E_DB_DIR")
	}
	tmp := t.TempDir()
	binary := filepath.Join(tmp, "arka-scanner")
	build := exec.Command("go", "build", "-race", "-o", binary, "./cmd/arka-scanner")
	build.Dir = "../.."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build scanner: %v\n%s", err, output)
	}
	unreadyURL := startScannerProcess(t, binary, t.TempDir())
	waitScannerStatus(t, unreadyURL, func(st wire.Status) bool {
		return st.GrypeVersion != "" && !st.Ready && !st.DBReady
	})
	res, err := http.Get(unreadyURL + wire.ReadyPath)
	mustOperations(t, err)
	assertScannerHTTP(t, res, http.StatusServiceUnavailable, false)

	sidecarURL := startScannerProcess(t, binary, dbDir)
	ready := waitScannerStatus(t, sidecarURL, func(st wire.Status) bool { return st.Ready })
	if !ready.DBReady || ready.DBAutoUpdate || ready.DBSchema == "" || ready.DBVersion == "" || ready.SyftVersion == "" {
		t.Fatalf("offline toolchain status: %+v", ready)
	}
	t.Logf("offline Syft %s Grype %s DB %s", ready.SyftVersion, ready.GrypeVersion, ready.DBVersion)
	res, err = http.Get(sidecarURL + wire.StatusPath)
	mustOperations(t, err)
	assertScannerHTTP(t, res, http.StatusUnauthorized, false)
	testScannerBackpressure(t, sidecarURL)

	remote, err := scannerclient.New(sidecarURL, sidecarFixtureToken)
	mustOperations(t, err)
	ctx, pg, cli, server, blob := newSupplyChainFixtureWithScanner(t, remote)
	status, err := cli.GetScannerStatus(ctx)
	mustOperations(t, err)
	if !status.Configured || !status.Connected || !status.Ready || status.DBVersion != ready.DBVersion {
		t.Fatalf("management scanner status: %+v", status)
	}

	first, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "scanner-a", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	second, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "scanner-b", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	group, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "scanner-group", Format: "raw", Type: "group", MemberIDs: []string{first.ID, second.ID}})
	mustOperations(t, err)

	artifact := vulnerableFixture(t)
	digest := sha256Hex(artifact)
	t.Cleanup(func() { mustOperations(t, blob.Delete(context.Background(), digest)) })
	paths := []string{"in-a.tgz", "in-b.tgz"}
	policy := api.UpsertSecurityPolicyRequest{ScannerDriver: "sidecar", ScanOnPublish: true,
		QuarantineEnabled: true, BlockUnscanned: true, BlockSeverity: "high"}
	p1, err := cli.UpsertRepositorySecurityPolicy(ctx, first.ID, policy)
	mustOperations(t, err)
	policy.ScanOnPublish = false
	p2, err := cli.UpsertRepositorySecurityPolicy(ctx, second.ID, policy)
	mustOperations(t, err)
	groupPolicy := policy
	enableGroupReuse := true
	groupPolicy.GroupScanReuse, groupPolicy.BlockSeverity = &enableGroupReuse, "critical"
	g1, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, groupPolicy)
	mustOperations(t, err)

	registry := *server.Client()
	registry.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request := func(method, repo, asset string, content []byte, expected int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+"/repository/"+repo+"/"+asset, bytes.NewReader(content))
		mustOperations(t, err)
		req.Header.Set("Authorization", "Bearer "+cli.Token)
		res, err := registry.Do(req)
		mustOperations(t, err)
		return assertScannerHTTP(t, res, expected, false)
	}
	request(http.MethodPut, first.Name, paths[0], artifact, http.StatusCreated)
	a := waitSidecarScan(t, ctx, cli, first.ID, paths[0])
	if a.SHA256 != digest || a.HighCount == 0 || a.ScannerEngine != wire.Engine || a.ScannerDBVersion != status.DBVersion ||
		a.PolicyRevision != p1.PolicyRevision || a.Reused {
		t.Fatalf("native Syft/Grype scan: %+v", a)
	}
	request(http.MethodGet, first.Name, paths[0], nil, http.StatusForbidden)
	docs, err := cli.GetAssetSBOM(ctx, a.AssetID, nil)
	mustOperations(t, err)
	assertScannerSBOMs(t, docs, digest, status.DBVersion)

	request(http.MethodPut, second.Name, paths[1], artifact, http.StatusCreated)
	blocked := request(http.MethodGet, second.Name, paths[1], nil, http.StatusForbidden)
	if !strings.Contains(blocked, "has not passed vulnerability scanning") {
		t.Fatalf("second asset should be unscanned directly: %s", blocked)
	}
	blocked = request(http.MethodGet, group.Name, paths[1], nil, http.StatusForbidden)
	if !strings.Contains(blocked, "vulnerabilities meet the high threshold") {
		t.Fatalf("strict source policy did not re-evaluate shared findings: %s", blocked)
	}
	detail, err := cli.GetRepositoryAssetDetail(ctx, second.ID, &client.GetRepositoryAssetDetailParams{Path: paths[1]})
	mustOperations(t, err)
	direct, err := cli.GetAssetSBOM(ctx, detail.Asset.ID, nil)
	mustOperations(t, err)
	if direct.Total != 0 {
		t.Fatalf("direct read should have no scan evidence before a job: %+v", direct)
	}
	reused, err := cli.GetAssetSBOM(ctx, detail.Asset.ID, &client.GetAssetSBOMParams{RepositoryID: &group.ID})
	mustOperations(t, err)
	assertScannerSBOMs(t, reused, digest, status.DBVersion)
	if reused.PolicyRevision != g1.PolicyRevision || reused.RepoID != group.ID || reused.Items[0].DocumentSHA256 != docs.Items[0].DocumentSHA256 {
		t.Fatalf("shared SBOM metadata: %+v", reused)
	}

	policy.BlockSeverity, policy.ScannerDriver = "critical", "grype"
	p3, err := cli.UpsertRepositorySecurityPolicy(ctx, second.ID, policy)
	mustOperations(t, err)
	if p3.PolicyRevision != p2.PolicyRevision+1 || p3.ScannerDriver != "grype" || p3.ScannerExecution != "sidecar" {
		t.Fatalf("threshold update revision: %d -> %d", p2.PolicyRevision, p3.PolicyRevision)
	}
	request(http.MethodGet, group.Name, paths[1], nil, http.StatusOK)
	groupPolicy.BlockSeverity = "high"
	g2, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, groupPolicy)
	mustOperations(t, err)
	if g2.PolicyRevision != g1.PolicyRevision+1 {
		t.Fatalf("group threshold revision: %d -> %d", g1.PolicyRevision, g2.PolicyRevision)
	}
	request(http.MethodGet, group.Name, paths[1], nil, http.StatusForbidden)

	waiver, err := cli.CreateQuarantineAllowlist(ctx, group.ID, api.CreateQuarantineAllowlistRequest{SHA256: digest, Reason: "temporary fixture exception"})
	mustOperations(t, err)
	g3, err := cli.GetRepositorySecurityPolicy(ctx, group.ID)
	mustOperations(t, err)
	if g3.PolicyRevision != g2.PolicyRevision+1 {
		t.Fatalf("allowlist create revision: %d -> %d", g2.PolicyRevision, g3.PolicyRevision)
	}
	request(http.MethodGet, group.Name, paths[1], nil, http.StatusOK)
	mustOperations(t, cli.DeleteQuarantineAllowlist(ctx, group.ID, waiver.ID))
	request(http.MethodGet, group.Name, paths[1], nil, http.StatusForbidden)
	seen := map[string]bool{}
	var ignored []string
	for _, finding := range a.Findings {
		if finding.Severity == "high" && !seen[finding.ID] {
			seen[finding.ID] = true
			ignored = append(ignored, finding.ID)
		}
	}
	groupPolicy.IgnoredVulnerabilityIDs = &ignored
	g4, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, groupPolicy)
	mustOperations(t, err)
	if g4.PolicyRevision != g3.PolicyRevision+2 {
		t.Fatalf("allowlist deletion and ignore change revision: %d -> %d", g3.PolicyRevision, g4.PolicyRevision)
	}
	legacyGroupPolicy := groupPolicy
	legacyGroupPolicy.ScannerDriver, legacyGroupPolicy.GroupScanReuse, legacyGroupPolicy.IgnoredVulnerabilityIDs = "grype", nil, nil
	g5, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, legacyGroupPolicy)
	mustOperations(t, err)
	if g5.PolicyRevision != g4.PolicyRevision {
		t.Fatalf("identical update changed policy revision: %d -> %d", g4.PolicyRevision, g5.PolicyRevision)
	}
	request(http.MethodGet, group.Name, paths[1], nil, http.StatusOK)
	_, err = cli.TriggerRepositoryScan(ctx, second.ID, api.TriggerScanRequest{AssetPath: paths[1], Scanner: "grype"})
	mustOperations(t, err)
	b := waitSidecarScan(t, ctx, cli, second.ID, paths[1])
	if !b.Reused || b.ScannerDBVersion != a.ScannerDBVersion || b.PolicyRevision != p3.PolicyRevision || b.HighCount != a.HighCount {
		t.Fatalf("digest cache scan: %+v", b)
	}
	var cacheRows int
	mustOperations(t, pg.Pool().QueryRow(ctx, "SELECT count(*) FROM scanner_artifact_evidence WHERE sha256=$1", digest).Scan(&cacheRows))
	if cacheRows != 1 {
		t.Fatalf("expected one persisted scanner result for both assets, got %d", cacheRows)
	}
	t.Logf("scanner reported %d real high findings, policy revisions %d to %d, and one cache row for two assets", a.HighCount, g1.PolicyRevision, g5.PolicyRevision)
	t.Run("group_sidecar_reuse_buffers_proxy", func(t *testing.T) {
		testScannerStreamingGroup(t, ctx, cli, server, artifact)
	})
}

func testScannerStreamingGroup(t *testing.T, ctx context.Context, cli *client.Client, registry *httptest.Server, artifact []byte) {
	t.Helper()
	feed := newSlowProxyBody(t, string(artifact))
	first := make(chan struct{})
	feed.beforeFirst, feed.headersSent = first, make(chan struct{})
	upstream := httptest.NewServer(feed)
	t.Cleanup(func() {
		feed.finish()
		upstream.CloseClientConnections()
		upstream.Close()
	})
	proxy, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "scanner-proxy", Format: "raw", Type: "proxy",
		Upstream: &api.UpstreamConfigInput{URL: upstream.URL, StreamingDownloadEnabled: new(true)}})
	mustOperations(t, err)
	group, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "scanner-proxy-group", Format: "raw", Type: "group", MemberIDs: []string{proxy.ID}})
	mustOperations(t, err)
	request := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, registry.URL+"/repository/"+group.Name+"/proxy.tgz", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+cli.Token)
		return registry.Client().Do(req)
	}
	pending := make(chan proxyResponse, 1)
	go func() {
		res, err := request()
		pending <- proxyResponse{resp: res, err: err}
	}()
	waitM4Signal(t, feed.headersSent)
	policy := api.UpsertSecurityPolicyRequest{ScannerDriver: "grype", ScannerExecution: "sidecar", QuarantineEnabled: true,
		BlockUnscanned: true, BlockSeverity: "critical", GroupScanReuse: new(false)}
	initial, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, policy)
	mustOperations(t, err)
	close(first)
	waitM4Signal(t, feed.firstSent)
	select {
	case early := <-pending:
		if early.resp != nil {
			early.resp.Body.Close()
		}
		t.Fatalf("Group sidecar policy allowed a response before buffering finished: %v", early.err)
	case <-time.After(250 * time.Millisecond):
	}
	feed.finish()
	assertVerdict := func(res *http.Response, status int, reason string) {
		t.Helper()
		body := assertScannerHTTP(t, res, status, false)
		if res.Header.Get(m4Mode) != "buffered" || res.Header.Get(m4Reason) != "scan_gate_enforced" {
			t.Fatalf("Group sidecar gate did not force buffering: %v", res.Header)
		}
		if status == http.StatusOK && body != string(artifact) || status != http.StatusOK &&
			(!strings.Contains(body, reason) || strings.Contains(body, string(artifact[:16]))) {
			t.Fatalf("unexpected Group sidecar verdict %d: %q", status, body)
		}
	}
	assertVerdict(m4Response(t, pending).resp, http.StatusForbidden, "has not passed vulnerability scanning")
	policy.GroupScanReuse = new(true)
	shared, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, policy)
	mustOperations(t, err)
	res, err := request()
	mustOperations(t, err)
	assertVerdict(res, http.StatusOK, "")
	policy.BlockSeverity = "high"
	blocked, err := cli.UpsertRepositorySecurityPolicy(ctx, group.ID, policy)
	mustOperations(t, err)
	if shared.PolicyRevision != initial.PolicyRevision+1 || blocked.PolicyRevision != shared.PolicyRevision+1 {
		t.Fatalf("unexpected Group policy revisions: %d, %d, %d", initial.PolicyRevision, shared.PolicyRevision, blocked.PolicyRevision)
	}
	res, err = request()
	mustOperations(t, err)
	assertVerdict(res, http.StatusForbidden, "vulnerabilities meet the high threshold")
}

func startScannerProcess(t *testing.T, binary, dbDir string) string {
	t.Helper()
	work := t.TempDir()
	logfile := filepath.Join(work, "scanner.log")
	output, err := os.Create(logfile)
	mustOperations(t, err)
	cmd := exec.Command(binary)
	cmd.Env = append(os.Environ(), "ARKA_SCANNER_TOKEN="+sidecarFixtureToken, "ARKA_SCANNER_LISTEN_ADDR=127.0.0.1:0",
		"ARKA_SCANNER_WORK_DIR="+filepath.Join(work, "artifacts"), "ARKA_SCANNER_GRYPE_DB_DIR="+dbDir,
		"GRYPE_DB_AUTO_UPDATE=false", "ARKA_SCANNER_MAX_CONCURRENT=1", "ARKA_SCANNER_MAX_QUEUE=1",
		"ARKA_SCANNER_MAX_ARTIFACT_BYTES=1048576", "ARKA_SCANNER_MAX_WORKSPACE_BYTES=4194304",
		"ARKA_SCANNER_DISK_QUOTA_BYTES=8388608")
	cmd.Stdout, cmd.Stderr = output, output
	mustOperations(t, cmd.Start())
	mustOperations(t, output.Close())
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		if err := cmd.Wait(); err != nil && !t.Failed() {
			t.Errorf("stop arka-scanner: %v", err)
		}
		if t.Failed() {
			raw, _ := os.ReadFile(logfile)
			t.Logf("arka-scanner output:\n%s", raw)
		}
	})
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		raw, _ := os.ReadFile(logfile)
		for _, line := range strings.Split(string(raw), "\n") {
			if _, fields, ok := strings.Cut(line, "arka-scanner listening addr="); ok {
				addr, _, _ := strings.Cut(fields, " ")
				if addr != "" {
					return "http://" + addr
				}
			}
		}
	}
	t.Fatal("scanner did not publish its bound address")
	return ""
}

func waitScannerStatus(t *testing.T, base string, predicate func(wire.Status) bool) wire.Status {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	var status wire.Status
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		res, err := client.Get(base + wire.HealthPath)
		if err == nil {
			err = json.NewDecoder(res.Body).Decode(&status)
			res.Body.Close()
			if err == nil && predicate(status) {
				return status
			}
		}
	}
	t.Fatalf("scanner status timed out: %+v", status)
	return status
}

func testScannerBackpressure(t *testing.T, base string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	makeRequest := func(ctx context.Context, reader io.Reader, filename, digest, token string) *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+wire.ScanPath, reader)
		mustOperations(t, err)
		req.Header.Set("Expect", "100-continue")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set(wire.FilenameHeader, filename)
		req.Header.Set(wire.DigestHeader, digest)
		return req
	}
	digest := sha256Hex([]byte("tiny"))
	res, err := http.DefaultClient.Do(makeRequest(ctx, strings.NewReader("tiny"), "artifact", digest, "mismatched-scanner-token"))
	mustOperations(t, err)
	assertScannerHTTP(t, res, http.StatusUnauthorized, false)
	hold := func() func() {
		r, w := io.Pipe()
		req := makeRequest(ctx, r, "artifact", digest, sidecarFixtureToken)
		done := make(chan struct{})
		go func() {
			defer close(done)
			res, err := http.DefaultClient.Do(req)
			if err == nil {
				res.Body.Close()
			}
		}()
		return func() {
			w.Close()
			<-done
		}
	}
	releaseActive := hold()
	defer releaseActive()
	waitScannerStatus(t, base, func(st wire.Status) bool { return st.Active == 1 })
	releaseQueue := hold()
	defer releaseQueue()
	waitScannerStatus(t, base, func(st wire.Status) bool { return st.Active == 1 && st.QueueDepth == 1 })
	res, err = http.DefaultClient.Do(makeRequest(ctx, strings.NewReader("tiny"), "artifact", digest, sidecarFixtureToken))
	mustOperations(t, err)
	assertScannerHTTP(t, res, http.StatusTooManyRequests, true)
	releaseActive()
	releaseQueue()
	waitScannerStatus(t, base, func(st wire.Status) bool { return st.Active == 0 && st.QueueDepth == 0 })

	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	f, err := zw.Create("oversized.txt")
	mustOperations(t, err)
	_, err = f.Write(make([]byte, 5<<20))
	mustOperations(t, err)
	mustOperations(t, zw.Close())
	res, err = http.DefaultClient.Do(makeRequest(ctx, bytes.NewReader(archive.Bytes()), "artifact.zip", sha256Hex(archive.Bytes()), sidecarFixtureToken))
	mustOperations(t, err)
	assertScannerHTTP(t, res, http.StatusServiceUnavailable, true)
	waitScannerStatus(t, base, func(st wire.Status) bool {
		return st.QueueRejectedTotal == 1 && st.DiskRejectedTotal == 1 && st.DiskUsedBytes == 0 && st.DiskReservedBytes == 0
	})
	t.Log("queue returned 429, expanded workspace returned 503, and both advertised Retry-After")
}

func assertScannerHTTP(t *testing.T, response *http.Response, code int, retry bool) string {
	t.Helper()
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	mustOperations(t, err)
	if response.StatusCode != code || (retry && response.Header.Get("Retry-After") == "") {
		t.Fatalf("HTTP %d retry %q, expected %d: %s", response.StatusCode, response.Header.Get("Retry-After"), code, body)
	}
	return string(body)
}

func vulnerableFixture(t *testing.T) []byte {
	t.Helper()
	// A lockfile alone is sufficient for Syft to catalog the dependency.
	const manifest = `{"name":"scanner-e2e","version":"1.0.0","lockfileVersion":2,"requires":true,"packages":{"":{"name":"scanner-e2e","version":"1.0.0","dependencies":{"lodash":"4.17.20"}},"node_modules/lodash":{"version":"4.17.20"}},"dependencies":{"lodash":{"version":"4.17.20"}}}`
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tr := tar.NewWriter(gz)
	mustOperations(t, tr.WriteHeader(&tar.Header{Name: "package/package-lock.json", Mode: 0600, Size: int64(len(manifest))}))
	_, err := tr.Write([]byte(manifest))
	mustOperations(t, err)
	mustOperations(t, tr.Close())
	mustOperations(t, gz.Close())
	return buf.Bytes()
}

func waitSidecarScan(t *testing.T, ctx context.Context, cli *client.Client, repo, path string) api.VulnerabilityScan {
	t.Helper()
	var scan api.VulnerabilityScan
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		list, err := cli.ListRepositoryScans(ctx, repo, &client.ListRepositoryScansParams{Path: &path})
		mustOperations(t, err)
		if list.Total == 1 {
			scan = list.Items[0]
			if scan.Status == "completed" {
				return scan
			}
		}
	}
	t.Fatalf("scan did not complete: %+v", scan)
	return scan
}

func assertScannerSBOMs(t *testing.T, docs api.AssetSBOMResponse, digest, dbVersion string) {
	t.Helper()
	if docs.Total != 2 || docs.SHA256 != digest || docs.Items[0].Format != "cyclonedx" || docs.Items[1].Format != "spdx" {
		t.Fatalf("unexpected SBOM response: %+v", docs)
	}
	for _, doc := range docs.Items {
		if doc.ComponentCount < 1 || doc.ScannerDBVersion != dbVersion || doc.Source != "scanner" || len(doc.DocumentSHA256) != 64 ||
			!bytes.Contains(doc.Document, []byte("lodash")) {
			t.Fatalf("invalid SBOM evidence: %+v", doc)
		}
	}
}
