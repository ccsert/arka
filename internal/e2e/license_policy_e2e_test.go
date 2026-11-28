package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/observability"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	azurestore "github.com/ccsert/arka/internal/storage/azure"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/google/uuid"
)

const (
	emptyCDX           = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`
	emptySPDX          = `{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","name":"empty","packages":[]}`
	cdxLicenseFixture  = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"name":"cdx-lib","version":"1","purl":"pkg:generic/cdx-lib@1","licenses":[{"expression":"MIT AND GPL-3.0-only"}]}]}`
	spdxLicenseFixture = `{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","name":"fixture","packages":[{"name":"spdx-lib","versionInfo":"2","licenseConcluded":"NOASSERTION","licenseDeclared":"GPL-3.0-only"}]}`
)

func TestLiveLicensePolicyGate(t *testing.T) {
	f := newOperationsFixture(t)
	var migrations int
	mustOperations(t, f.db.Pool().QueryRow(f.ctx, "SELECT count(*) FROM schema_migrations WHERE version <= '0021_license_policy_gate.sql'").Scan(&migrations))
	if migrations != 21 {
		t.Fatalf("installed migration count through 0021: %d", migrations)
	}

	bus := events.NewBus()
	metrics := observability.NewMetrics()
	svc := security.NewService(f.db, f.db, f.kernel.ResolveBlobStore, bus)
	svc.SetLicenseObserver(metrics.RecordLicenseEvaluation)
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("fs", fsstore.Factory)
	blobs.MustRegister("s3", s3store.Factory)
	blobs.MustRegister("azure_blob", azurestore.Factory)
	guarded := core.NewKernel(core.KernelOptions{Store: f.db, Auth: f.kernel.Auth(), Formats: f.kernel.Formats(),
		BlobStores: blobs, DownloadGuard: svc, DefaultPoolID: f.defaultPool.ID, Events: bus, Metrics: metrics,
		Presign: core.PresignConfig{Enabled: true}})
	t.Cleanup(func() { mustOperations(t, guarded.Shutdown(f.ctx)) })
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: guarded, Security: f.db, SecurityService: svc, Operations: f.db,
		Hardening: config.HTTPHardening{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}},
	}).Handler())
	t.Cleanup(server.Close)
	cli := client.New(server.URL, f.auth.Token)
	repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "license-hosted", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	repoID, err := domain.ParseRepoID(repo.ID)
	mustOperations(t, err)
	for _, path := range []string{"cdx.tgz", "spdx.tgz", "uploaded.tgz"} {
		mustOperations(t, cli.UploadAsset(f.ctx, repo.Name, path, strings.NewReader(path+" payload "+repo.ID), "text/plain"))
	}
	cdx := seedLicenseEvidence(t, f.ctx, f.db, repoID, "cdx.tgz", cdxLicenseFixture, emptySPDX)
	spdx := seedLicenseEvidence(t, f.ctx, f.db, repoID, "spdx.tgz", emptyCDX, spdxLicenseFixture)
	_, err = cli.UpsertAssetSBOM(f.ctx, repo.ID, api.UpsertSBOMRequest{AssetPath: "uploaded.tgz", Format: "cyclonedx", Document: json.RawMessage(cdxLicenseFixture)})
	mustOperations(t, err)

	policy, err := cli.GetRepositorySecurityPolicy(f.ctx, repo.ID)
	mustOperations(t, err)
	if policy.LicensePolicyMode != "off" || policy.PolicyRevision != 0 || policy.AllowedLicenses == nil || policy.LicenseExemptions == nil {
		t.Fatalf("default policy: %+v", policy)
	}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{LicensePolicyMode: "invalid"})
	if !operationProblem(err, http.StatusUnprocessableEntity, "invalid_input") && !operationProblem(err, http.StatusBadRequest, "invalid_input") {
		t.Fatalf("invalid mode: %v", err)
	}
	_, _, err = cli.DoOperation(f.ctx, "updateRepositoryLicensePolicy", map[string]string{"id": repo.ID}, nil,
		strings.NewReader(`{"licenseExemptions":[{"assetPath":"cdx.tgz","reason":"test","expiresAt":"tomorrow"}]}`))
	if !operationProblem(err, http.StatusUnprocessableEntity, "invalid_input") && !operationProblem(err, http.StatusBadRequest, "invalid_input") {
		t.Fatalf("invalid expiry: %v", err)
	}
	legacy := api.UpsertSecurityPolicyRequest{ScannerDriver: "grype", ScannerExecution: "sidecar", ScanOnPublish: false, BlockSeverity: "high"}
	base, err := cli.UpsertRepositorySecurityPolicy(f.ctx, repo.ID, legacy)
	mustOperations(t, err)
	audit := api.LicensePolicyInput{LicensePolicyMode: "audit", DeniedLicenses: &[]string{"gpl-3.0-only", "GPL-3.0-only"}}
	active, err := cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, audit)
	mustOperations(t, err)
	if active.PolicyRevision != base.PolicyRevision+1 || active.ScannerExecution != "sidecar" || active.BlockSeverity != "high" ||
		len(active.DeniedLicenses) != 1 || active.DeniedLicenses[0] != "GPL-3.0-only" {
		t.Fatalf("selective license update: %+v", active)
	}
	again, err := cli.UpsertRepositorySecurityPolicy(f.ctx, repo.ID, legacy)
	mustOperations(t, err)
	if again.PolicyRevision != active.PolicyRevision || again.LicensePolicyMode != "audit" {
		t.Fatalf("legacy update changed license policy: %+v", again)
	}

	for _, asset := range []domain.Asset{cdx, spdx} {
		body, _ := licenseDownload(t, cli, repo.Name, asset.Path, 200)
		if body != asset.Path+" payload "+repo.ID {
			t.Fatalf("audit download body: %q", body)
		}
		sbom, err := cli.GetAssetSBOM(f.ctx, asset.ID.String(), nil)
		mustOperations(t, err)
		if sbom.License.Outcome != "audit_violation" || sbom.PolicyRevision != active.PolicyRevision ||
			sbom.License.ComponentCount != 1 || len(sbom.License.Components) != 1 || len(sbom.License.Violations) != 1 ||
			sbom.License.Components[0].NormalizedExpression == "" || sbom.License.UnknownRate != 0 {
			t.Fatalf("asset SBOM license assessment: %+v", sbom.License)
		}
	}
	summary, err := cli.GetRepositoryLicenseCompliance(f.ctx, repo.ID, &client.GetRepositoryLicenseComplianceParams{Limit: new(1), Offset: new(1), Top: new(1)})
	mustOperations(t, err)
	if summary.AssetCount != 3 || summary.ScannedAssetCount != 2 || summary.UnknownAssetCount != 1 ||
		summary.AuditViolationCount != 2 || summary.Total != 2 || len(summary.Items) != 1 || summary.Items[0].AssetPath != "spdx.tgz" ||
		len(summary.LicenseDistribution) != 1 {
		t.Fatalf("audit summary: %+v", summary)
	}
	assertLicenseSummaryScope(t, f, cli, repo)

	expires := time.Now().Add(time.Hour)
	exemptions := []api.LicenseExemptionInput{{PURL: "pkg:generic/cdx-lib@1", AssetPath: cdx.Path,
		LicenseExpression: "mit AND gpl-3.0-only", Reason: "reviewed exception", ExpiresAt: expires},
		{PackageName: "spdx-lib", Reason: "expired exception", ExpiresAt: expires.Add(-2 * time.Hour)}}
	legacy.LicensePolicyInput = api.LicensePolicyInput{LicensePolicyMode: "enforce", BlockUnknownLicense: new(true), LicenseExemptions: &exemptions}
	enforced, err := cli.UpsertRepositorySecurityPolicy(f.ctx, repo.ID, legacy)
	mustOperations(t, err)
	if enforced.PolicyRevision != active.PolicyRevision+1 || enforced.LicensePolicyMode != "enforce" ||
		len(enforced.LicenseExemptions) != 2 || enforced.LicenseExemptions[0].CreatedBy != "admin" {
		t.Fatalf("enforce policy read-back: %+v", enforced)
	}
	licenseDownload(t, cli, repo.Name, cdx.Path, 200)
	body, hdr := licenseDownload(t, cli, repo.Name, spdx.Path, 403)
	assertLicenseProblem(t, body, hdr, repo.ID, "spdx-lib", "GPL-3.0-only", "denied_license")
	body, hdr = licenseDownload(t, cli, repo.Name, "uploaded.tgz", 403)
	assertLicenseProblem(t, body, hdr, repo.ID, "", "", "unknown_license")
	detail, err := cli.GetRepositoryAssetDetail(f.ctx, repo.ID, &client.GetRepositoryAssetDetailParams{Path: cdx.Path})
	mustOperations(t, err)
	if detail.Security == nil || detail.Security.License == nil || detail.Security.License.Outcome != "exempted" {
		t.Fatalf("asset detail: %+v", detail.Security)
	}

	t.Run("nested Group and filesystem offload", func(t *testing.T) { testLicenseGroupFS(t, f, cli) })
	t.Run("proxy buffering", func(t *testing.T) { testLicenseProxy(t, f, cli) })
	t.Run("RustFS presign", func(t *testing.T) { testLicensePresign(t, f, cli) })
	t.Run("Azure Blob presign", func(t *testing.T) { testLicenseAzurePresign(t, f, cli) })

	logs, err := cli.ListAuditEvents(f.ctx, &client.ListAuditEventsParams{Action: new("asset.download.license_evaluated"), Outcome: new("audit_violation")})
	mustOperations(t, err)
	if len(logs.Items) < 2 {
		t.Fatalf("license evaluation audit was not persisted: %+v", logs)
	}
	recorder := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "/metrics", nil))
	for _, metric := range []string{
		`arka_license_policy_evaluations_total{mode="audit",outcome="audit_violation"}`,
		`arka_license_policy_evaluations_total{mode="enforce",outcome="blocked"}`,
		`arka_license_policy_evaluations_total{mode="enforce",outcome="exempted"}`,
	} {
		if !strings.Contains(recorder.Body.String(), metric) {
			t.Fatalf("missing metric: %s", metric)
		}
	}
}

func assertLicenseSummaryScope(t *testing.T, f operationsFixture, cli *client.Client, repo api.Repository) {
	t.Helper()
	member, err := cli.CreateUser(f.ctx, api.CreateUserRequest{Username: "license-reader", Role: "member", Password: "license-read-test-pass"})
	mustOperations(t, err)
	selector, err := cli.CreateContentSelector(f.ctx, api.ContentSelectorInput{Name: "visible-license-" + repo.ID, Expression: `path == '/cdx.tgz'`})
	mustOperations(t, err)
	_, err = cli.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{UserID: member.ID, Permission: "read", SelectorID: selector.ID})
	mustOperations(t, err)
	viewer := client.New(cli.BaseURL, "")
	login, err := viewer.Login(f.ctx, api.LoginRequest{Username: member.Username, Password: "license-read-test-pass"})
	mustOperations(t, err)
	viewer.Token = login.Token
	summary, err := viewer.GetRepositoryLicenseCompliance(f.ctx, repo.ID, nil)
	mustOperations(t, err)
	if summary.AssetCount != 1 || summary.Total != 1 || len(summary.Items) != 1 || summary.Items[0].AssetPath != "cdx.tgz" {
		t.Fatalf("selector-scoped summary: %+v", summary)
	}
	_, err = viewer.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{LicensePolicyMode: "off"})
	if !operationProblem(err, http.StatusForbidden, "forbidden") {
		t.Fatalf("reader changed policy: %v", err)
	}
}

func testLicenseGroupFS(t *testing.T, f operationsFixture, cli *client.Client) {
	pool, err := cli.CreateStoragePool(f.ctx, api.CreateStoragePoolRequest{Name: "license-fs", Driver: "fs", RootDir: t.TempDir(),
		FSAccelEnabled: new(true), FSAccelPrefix: "/internal-licenses"})
	mustOperations(t, err)
	leaf, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "license-leaf", Type: "hosted", Format: "raw", PoolID: pool.ID})
	mustOperations(t, err)
	mid, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "license-mid", Type: "group", Format: "raw", MemberIDs: []string{leaf.ID}})
	mustOperations(t, err)
	root, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "license-root", Type: "group", Format: "raw", MemberIDs: []string{mid.ID}})
	mustOperations(t, err)
	const path = "group.tgz"
	mustOperations(t, cli.UploadAsset(f.ctx, leaf.Name, path, strings.NewReader("nested payload"), "text/plain"))
	id, err := domain.ParseRepoID(leaf.ID)
	mustOperations(t, err)
	a := seedLicenseEvidence(t, f.ctx, f.db, id, path, emptyCDX, spdxLicenseFixture)
	deny := &[]string{"GPL-3.0-only"}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, mid.ID, api.LicensePolicyInput{LicensePolicyMode: "audit", DeniedLicenses: deny})
	mustOperations(t, err)
	body, hdr := licenseDownload(t, cli, root.Name, path, 200)
	if body != "" || !strings.HasPrefix(hdr.Get("X-Accel-Redirect"), "/internal-licenses/") {
		t.Fatalf("expected filesystem offload: %q %v", body, hdr)
	}
	summary, err := cli.GetRepositoryLicenseCompliance(f.ctx, mid.ID, nil)
	mustOperations(t, err)
	if summary.ScannedAssetCount != 1 || len(summary.Items) != 1 || summary.Items[0].SourceRepoID != leaf.ID {
		t.Fatalf("Group summary: %+v", summary)
	}
	sbom, err := cli.GetAssetSBOM(f.ctx, a.ID.String(), &client.GetAssetSBOMParams{RepositoryID: &mid.ID})
	mustOperations(t, err)
	if sbom.License.Outcome != "audit_violation" {
		t.Fatalf("Group asset decision: %+v", sbom.License)
	}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, mid.ID, api.LicensePolicyInput{LicensePolicyMode: "enforce"})
	mustOperations(t, err)
	body, hdr = licenseDownload(t, cli, root.Name, path, 403)
	assertLicenseProblem(t, body, hdr, mid.ID, "spdx-lib", "GPL-3.0-only", "denied_license")
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, leaf.ID, api.LicensePolicyInput{LicensePolicyMode: "enforce", DeniedLicenses: deny})
	mustOperations(t, err)
	body, hdr = licenseDownload(t, cli, leaf.Name, path, 403)
	assertLicenseProblem(t, body, hdr, leaf.ID, "spdx-lib", "GPL-3.0-only", "denied_license")
}

func testLicenseProxy(t *testing.T, f operationsFixture, cli *client.Client) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "proxy license fixture")
	}))
	t.Cleanup(upstream.Close)
	repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "license-proxy", Type: "proxy", Format: "raw",
		Upstream: &api.UpstreamConfigInput{URL: upstream.URL, StreamingDownloadEnabled: new(true)}})
	mustOperations(t, err)
	policy := api.LicensePolicyInput{LicensePolicyMode: "audit", BlockUnknownLicense: new(true), DeniedLicenses: &[]string{"GPL-3.0-only"}}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, policy)
	mustOperations(t, err)
	const path = "proxy.tgz"
	body, hdr := licenseDownload(t, cli, repo.Name, path, 200)
	if body != "proxy license fixture" || hdr.Get(m4Mode) != "buffered" || hdr.Get(m4Reason) != "scan_gate_enforced" {
		t.Fatalf("audit proxy boundary: %q %v", body, hdr)
	}
	id, err := domain.ParseRepoID(repo.ID)
	mustOperations(t, err)
	seedLicenseEvidence(t, f.ctx, f.db, id, path, cdxLicenseFixture, emptySPDX)
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{LicensePolicyMode: "enforce"})
	mustOperations(t, err)
	body, hdr = licenseDownload(t, cli, repo.Name, path, 403)
	assertLicenseProblem(t, body, hdr, repo.ID, "cdx-lib", "MIT AND GPL-3.0-only", "denied_license")
	if hdr.Get(m4Mode) != "buffered" || hdr.Get(m4Reason) != "scan_gate_enforced" {
		t.Fatalf("enforce proxy buffering: %v", hdr)
	}
}

func testLicensePresign(t *testing.T, f operationsFixture, cli *client.Client) {
	endpoint := os.Getenv("ARKA_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("set ARKA_TEST_S3_ENDPOINT for live license-gated presign")
	}
	pool, err := cli.CreateStoragePool(f.ctx, api.CreateStoragePoolRequest{Name: "license-s3", Driver: "s3", Endpoint: endpoint,
		Bucket: "arka-license-" + uuid.NewString(), AccessKey: os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("ARKA_TEST_S3_SECRET_KEY")})
	mustOperations(t, err)
	assertLicensePresign(t, f, cli, pool, "license-presign-s3")
}

func testLicenseAzurePresign(t *testing.T, f operationsFixture, cli *client.Client) {
	endpoint, key := os.Getenv("ARKA_TEST_AZURE_ENDPOINT"), os.Getenv("ARKA_TEST_AZURE_KEY")
	if endpoint == "" || key == "" {
		t.Skip("set the isolated Azure emulator endpoint and account key for license-gated presign")
	}
	const account = "arkatest"
	container := "arka-license-" + uuid.NewString()
	credential, err := azblob.NewSharedKeyCredential(account, key)
	mustOperations(t, err)
	service, err := azblob.NewClientWithSharedKeyCredential(endpoint, credential, nil)
	mustOperations(t, err)
	_, err = service.CreateContainer(f.ctx, container, nil)
	mustOperations(t, err)
	t.Cleanup(func() {
		_, err := service.DeleteContainer(f.ctx, container, nil)
		mustOperations(t, err)
	})
	pool, err := cli.CreateStoragePool(f.ctx, api.CreateStoragePoolRequest{Name: "license-azure", Driver: "azure_blob",
		AccountName: account, AccountKey: key, Container: container, Endpoint: endpoint})
	mustOperations(t, err)
	assertLicensePresign(t, f, cli, pool, "license-presign-azure")
}

func assertLicensePresign(t *testing.T, f operationsFixture, cli *client.Client, pool api.StoragePool, name string) {
	t.Helper()
	repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: "raw", PoolID: pool.ID})
	mustOperations(t, err)
	const path = "presign.tgz"
	payload := name + " license payload " + repo.ID
	mustOperations(t, cli.UploadAsset(f.ctx, repo.Name, path, strings.NewReader(payload), "text/plain"))
	id, err := domain.ParseRepoID(repo.ID)
	mustOperations(t, err)
	seedLicenseEvidence(t, f.ctx, f.db, id, path, emptyCDX, spdxLicenseFixture)
	deny := &[]string{"GPL-3.0-only"}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{LicensePolicyMode: "audit", DeniedLicenses: deny})
	mustOperations(t, err)
	_, hdr := licenseDownload(t, cli, repo.Name, path, 302)
	if hdr.Get("X-Arka-Offload") != "presign" || hdr.Get("Location") == "" {
		t.Fatalf("audit presign response: %v", hdr)
	}
	req, err := http.NewRequestWithContext(f.ctx, "GET", hdr.Get("Location"), nil)
	mustOperations(t, err)
	resp, err := http.DefaultClient.Do(req)
	mustOperations(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	mustOperations(t, err)
	if resp.StatusCode != 200 || string(data) != payload {
		t.Fatalf("redeem presign: %d %q", resp.StatusCode, data)
	}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{LicensePolicyMode: "enforce"})
	mustOperations(t, err)
	body, hdr := licenseDownload(t, cli, repo.Name, path, 403)
	assertLicenseProblem(t, body, hdr, repo.ID, "spdx-lib", "GPL-3.0-only", "denied_license")
	exemptions := []api.LicenseExemptionInput{{AssetPath: path, Reason: "approved for redistribution", ExpiresAt: time.Now().Add(time.Hour)}}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{LicenseExemptions: &exemptions})
	mustOperations(t, err)
	body, hdr = licenseDownload(t, cli, repo.Name, path, 200)
	if body != payload || hdr.Get("Location") != "" || hdr.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("exemption-dependent response: %q %v", body, hdr)
	}
	_, err = cli.UpdateRepositoryLicensePolicy(f.ctx, repo.ID, api.LicensePolicyInput{DeniedLicenses: &[]string{}})
	mustOperations(t, err)
	licenseDownload(t, cli, repo.Name, path, 302)
}

func seedLicenseEvidence(t *testing.T, ctx context.Context, db *postgres.Store, repo domain.RepoID, path, cdx, spdx string) domain.Asset {
	t.Helper()
	a, err := db.GetAssetByPath(ctx, repo, path)
	mustOperations(t, err)
	id, now := domain.NewVulnerabilityScanID(), time.Now().UTC()
	jobID := domain.AsyncJobID{UUID: id.UUID}
	scan := domain.VulnerabilityScan{ID: id, RepoID: repo, AssetID: &a.ID, AssetPath: path, SHA256: a.SHA256, Scanner: wire.SidecarDriver, Status: "pending"}
	_, err = db.QueueVulnerabilityScan(ctx, scan, domain.AsyncJob{ID: jobID, RepoID: &repo, Kind: domain.JobKindVulnerabilityScan})
	mustOperations(t, err)
	job, ok, err := db.ClaimNextAsyncJob(ctx, "license-fixture", time.Minute)
	mustOperations(t, err)
	if !ok || job.ID != jobID {
		t.Fatalf("claim scanner job: %+v", job)
	}
	lease := spi.JobLeaseContext(ctx, job)
	scan.Status, scan.ScannedAt = "completed", &now
	scan.ScannerEngine, scan.ScannerEngineVersion, scan.ScannerDBVersion, scan.ScannerInputProfile = wire.Engine, "syft/grype", "fixture-db", wire.InputProfile(path)
	evidence := domain.ScannerEvidence{SHA256: a.SHA256, InputProfile: scan.ScannerInputProfile, Engine: scan.ScannerEngine,
		EngineVersion: scan.ScannerEngineVersion, DBVersion: scan.ScannerDBVersion, DBBuiltAt: now,
		CycloneDX: json.RawMessage(cdx), SPDX: json.RawMessage(spdx)}
	_, err = db.CompleteScannerScan(lease, scan, evidence)
	mustOperations(t, err)
	mustOperations(t, db.CompleteAsyncJob(lease, jobID, nil))
	return a
}

func licenseDownload(t *testing.T, cli *client.Client, repo, path string, status int) (string, http.Header) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", fmt.Sprintf("%s/repository/%s/%s", cli.BaseURL, repo, path), nil)
	mustOperations(t, err)
	req.Header.Set("Authorization", "Bearer "+cli.Token)
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	httpClient := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := httpClient.Do(req)
	mustOperations(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	mustOperations(t, err)
	if resp.StatusCode != status {
		t.Fatalf("%s = %d want %d, response %s %v", req.URL.Path, resp.StatusCode, status, data, resp.Header)
	}
	return string(data), resp.Header
}

func assertLicenseProblem(t *testing.T, body string, hdr http.Header, repoID, component, expression, reason string) {
	t.Helper()
	var errorBody api.ProblemError
	err := json.Unmarshal([]byte(body), &errorBody)
	if err != nil || errorBody.Status != 403 || errorBody.Code != "quarantined" || errorBody.LicensePolicy == nil ||
		errorBody.RequestID == "" || errorBody.RequestID != hdr.Get("X-Request-Id") || hdr.Get("Content-Type") != "application/problem+json" ||
		hdr.Get("Location") != "" || hdr.Get("X-Accel-Redirect") != "" ||
		errorBody.LicensePolicy.RepoID != repoID || errorBody.LicensePolicy.Mode != "enforce" || len(errorBody.LicensePolicy.Violations) != 1 {
		t.Fatalf("license problem: %s %v decode=%v", body, hdr, err)
	}
	v := errorBody.LicensePolicy.Violations[0]
	if v.ComponentName != component || v.LicenseExpression != expression || v.Reason != reason || v.Exempted {
		t.Fatalf("license violation: %+v", v)
	}
}
