package e2e

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	scannerclient "github.com/ccsert/arka/internal/scanner/client"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresRustFSV04SupplyChain(t *testing.T) {
	ctx, pg, cli, server, blob := newSupplyChainFixture(t)
	noRedirect := *server.Client()
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	request := func(method, path, content string, headers http.Header, want int) (http.Header, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, strings.NewReader(content))
		mustOperations(t, err)
		if headers != nil {
			req.Header = headers.Clone()
		}
		req.Header.Set("Authorization", "Bearer "+cli.Token)
		res, err := noRedirect.Do(req)
		mustOperations(t, err)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		mustOperations(t, err)
		if res.StatusCode != want {
			t.Fatalf("%s %s: status %d, want %d: %s", method, path, res.StatusCode, want, body)
		}
		return res.Header, body
	}
	createRepo := func(name, format string) api.Repository {
		t.Helper()
		repo, err := cli.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Format: format, Type: "hosted"})
		mustOperations(t, err)
		return repo
	}
	repo := createRepo("supply-chain", "raw")
	policy, err := cli.GetRepositorySecurityPolicy(ctx, repo.ID)
	mustOperations(t, err)
	if policy.QuarantineEnabled || policy.ScanOnPublish || policy.BlockSeverity != "critical" || policy.ScannerDriver != "builtin" {
		t.Fatalf("policy defaults: %+v", policy)
	}
	const prefix = "/repository/supply-chain/"
	cleanBody := "arka clean supply chain artifact"
	badBody := "ARKA-TEST-CVE-CRITICAL-2026-0001"
	for _, content := range []string{cleanBody, badBody} {
		t.Cleanup(func() { mustOperations(t, blob.Delete(context.Background(), sha256Hex([]byte(content)))) })
	}
	request(http.MethodPut, prefix+"before.txt", cleanBody, nil, http.StatusCreated)
	request(http.MethodGet, prefix+"before.txt", "", nil, http.StatusFound)
	in := api.UpsertSecurityPolicyRequest{ScanOnPublish: true, QuarantineEnabled: true, BlockUnscanned: true}
	policy, err = cli.UpsertRepositorySecurityPolicy(ctx, repo.ID, in)
	mustOperations(t, err)
	if !policy.QuarantineEnabled || !policy.BlockUnscanned || policy.ScannerDriver != "builtin" {
		t.Fatalf("saved policy: %+v", policy)
	}
	request(http.MethodGet, prefix+"before.txt", "", nil, http.StatusForbidden)
	request(http.MethodPut, prefix+"clean.txt", cleanBody, nil, http.StatusCreated)
	request(http.MethodPut, prefix+"bad.txt", badBody, nil, http.StatusCreated)
	for _, file := range []string{"clean.txt", "bad.txt"} {
		var scan api.VulnerabilityScan
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			list, err := cli.ListRepositoryScans(ctx, repo.ID, &client.ListRepositoryScansParams{Path: &file})
			mustOperations(t, err)
			if list.Total == 1 {
				scan = list.Items[0]
			}
			if scan.Status == "completed" {
				break
			}
		}
		if scan.Status != "completed" {
			t.Fatalf("%s scan did not complete: %+v", file, scan)
		}
		detail, err := cli.GetVulnerabilityScan(ctx, scan.ID)
		mustOperations(t, err)
		if detail.Status != "completed" || detail.AssetPath != file || (file == "bad.txt" && detail.CriticalCount != 1) {
			t.Fatalf("unexpected scan: %+v", detail)
		}
	}
	headers, body := request(http.MethodGet, prefix+"clean.txt", "", nil, http.StatusOK)
	if string(body) != cleanBody || headers.Get("Location") != "" {
		t.Fatalf("clean artifact response: %s, %v", body, headers)
	}
	for _, test := range []struct {
		method  string
		headers http.Header
	}{
		{http.MethodGet, nil},
		{http.MethodHead, nil},
		{http.MethodGet, http.Header{"Range": {"bytes=0-2"}}},
		{http.MethodGet, http.Header{"If-None-Match": {"*"}}},
	} {
		h, _ := request(test.method, prefix+"bad.txt", "", test.headers, http.StatusForbidden)
		if h.Get("Location") != "" || h.Get("X-Arka-Error-Code") != "quarantined" {
			t.Fatalf("quarantined response headers: %v", h)
		}
	}
	exception, err := cli.CreateQuarantineAllowlist(ctx, repo.ID, api.CreateQuarantineAllowlistRequest{CVEID: "CVE-2026-0001", Reason: "engineering break-glass"})
	mustOperations(t, err)
	request(http.MethodGet, prefix+"bad.txt", "", nil, http.StatusOK)
	mustOperations(t, cli.DeleteQuarantineAllowlist(ctx, repo.ID, exception.ID))
	request(http.MethodGet, prefix+"bad.txt", "", nil, http.StatusForbidden)
	expired := time.Now().Add(-time.Minute)
	_, err = cli.CreateQuarantineAllowlist(ctx, repo.ID, api.CreateQuarantineAllowlistRequest{CVEID: "CVE-2026-0001", Reason: "expired fixture", ExpiresAt: &expired})
	mustOperations(t, err)
	request(http.MethodGet, prefix+"bad.txt", "", nil, http.StatusForbidden)

	for _, doc := range []api.UpsertSBOMRequest{
		{AssetPath: "clean.txt", Format: "spdx", Document: json.RawMessage(`{"spdxVersion":"SPDX-2.3","SPDXID":"SPDXRef-DOCUMENT","name":"demo","packages":[{"name":"demo"}]}`)},
		{AssetPath: "clean.txt", Format: "cyclonedx", Document: json.RawMessage(`{"bomFormat":"CycloneDX","specVersion":"1.6","components":[{"name":"demo"}]}`)},
	} {
		result, err := cli.UpsertAssetSBOM(ctx, repo.ID, doc)
		mustOperations(t, err)
		if result.ComponentCount != 1 || result.Format != doc.Format {
			t.Fatalf("unexpected SBOM: %+v", result)
		}
	}
	sboms, err := cli.ListRepositorySBOMs(ctx, repo.ID, &client.ListRepositorySBOMsParams{Path: new("clean.txt")})
	mustOperations(t, err)
	if sboms.Total != 2 {
		t.Fatalf("SBOM count: %d", sboms.Total)
	}

	key, err := cli.GenerateSigningKey(ctx, api.GenerateSigningKeyRequest{Name: "CI provenance", Algorithm: "ecdsa-p256", RepoID: repo.ID})
	mustOperations(t, err)
	id, err := domain.ParseSigningKeyID(key.ID)
	mustOperations(t, err)
	redactedKey, err := pg.GetSigningKey(ctx, id)
	mustOperations(t, err)
	if strings.Contains(redactedKey.PrivateKeyPEM, "BEGIN") {
		t.Fatal("GetSigningKey must not load private key material")
	}
	var envelope string
	if err := pg.Pool().QueryRow(ctx, "SELECT private_key_pem FROM signing_keys WHERE id=$1", id).Scan(&envelope); err != nil {
		t.Fatalf("load encrypted signing key: %v", err)
	}
	keys, err := config.CredentialKeys()
	mustOperations(t, err)
	if !strings.HasPrefix(envelope, "enc:v1:"+keys.ActiveID()+":") || strings.Contains(envelope, "PRIVATE KEY") {
		t.Fatal("signing key was not stored using the active credential envelope")
	}
	privPEM, _, err := keys.Open("signing_keys.private_key_pem/"+id.String(), envelope)
	mustOperations(t, err)
	pemKey, _ := pem.Decode([]byte(privPEM))
	if pemKey == nil {
		t.Fatal("decrypted signing key must be PEM-encoded")
	}
	private, err := x509.ParsePKCS8PrivateKey(pemKey.Bytes)
	mustOperations(t, err)
	payload := fmt.Appendf(nil, `{ "critical": { "type": "cosign container image signature", "image": { "docker-manifest-digest": "sha256:%s" } } }`, sha256Hex([]byte(cleanBody)))
	digest := sha256.Sum256(payload)
	signature, err := ecdsa.SignASN1(rand.Reader, private.(*ecdsa.PrivateKey), digest[:])
	mustOperations(t, err)
	attached, err := cli.AttachAssetSignature(ctx, repo.ID, api.AttachAssetSignatureRequest{AssetPath: "clean.txt", Scheme: "cosign", KeyID: key.ID,
		Payload: payload, Signature: base64.StdEncoding.EncodeToString(signature)})
	mustOperations(t, err)
	if !attached.Verified || attached.KeyID != key.Fingerprint || attached.PayloadBase64 != base64.StdEncoding.EncodeToString(payload) {
		t.Fatalf("unexpected signature: %+v", attached)
	}
	_, publicJSON := request(http.MethodGet, "/api/v1/security/signing-keys/"+key.ID+"/public-key", "", nil, http.StatusOK)
	if bytes.Contains(publicJSON, []byte("PRIVATE KEY")) || bytes.Contains(publicJSON, []byte("privateKeyPem")) {
		t.Fatal("private key in public response")
	}
	public, err := client.New(server.URL, "").GetSigningPublicKey(ctx, key.ID)
	mustOperations(t, err)
	if public.PublicKeyArmored != key.PublicKeyArmored {
		t.Fatal("anonymous public key mismatch")
	}
	in.RequireSignature = true
	_, err = cli.UpsertRepositorySecurityPolicy(ctx, repo.ID, in)
	mustOperations(t, err)
	request(http.MethodGet, prefix+"clean.txt", "", nil, http.StatusOK)
	_, body = request(http.MethodGet, prefix+"bad.txt", "", nil, http.StatusForbidden)
	if !bytes.Contains(body, []byte("verified signature required")) {
		t.Fatalf("unexpected unsigned response: %s", body)
	}
	mustOperations(t, cli.DeleteSigningKey(ctx, key.ID))
	request(http.MethodGet, prefix+"clean.txt", "", nil, http.StatusForbidden)

	for _, fixture := range []struct{ name, release, key, sig, clear string }{
		{"apt", "dists/stable/Release", "key.gpg", "dists/stable/Release.gpg", "dists/stable/InRelease"},
		{"rpm", "repodata/repomd.xml", "repodata/repomd.xml.key", "repodata/repomd.xml.asc", ""},
	} {
		repo := createRepo("signed-"+fixture.name, fixture.name)
		base := "/repository/" + repo.Name + "/"
		request(http.MethodGet, base+fixture.sig, "", nil, http.StatusNotFound)
		_, err := cli.GenerateSigningKey(ctx, api.GenerateSigningKeyRequest{Name: fixture.name + " Release", Algorithm: "rsa-2048", RepoID: repo.ID})
		mustOperations(t, err)
		_, pub := request(http.MethodGet, base+fixture.key, "", nil, http.StatusOK)
		_, release := request(http.MethodGet, base+fixture.release, "", nil, http.StatusOK)
		_, sig := request(http.MethodGet, base+fixture.sig, "", nil, http.StatusOK)
		mustOperations(t, signing.VerifyDetachedASCII(pub, sig, release))
		if fixture.clear != "" {
			_, clear := request(http.MethodGet, base+fixture.clear, "", nil, http.StatusOK)
			mustOperations(t, signing.VerifyClearsign(pub, clear))
		}
	}
}

func newSupplyChainFixture(t *testing.T, additionalFormats ...spi.FormatDriver) (context.Context, *postgres.Store, *client.Client, *httptest.Server, spi.BlobStore) {
	t.Helper()
	return newSupplyChainFixtureWithScanner(t, nil, additionalFormats...)
}

func newSupplyChainFixtureWithScanner(t *testing.T, scanner *scannerclient.Client, additionalFormats ...spi.FormatDriver) (context.Context, *postgres.Store, *client.Client, *httptest.Server, spi.BlobStore) {
	t.Helper()
	dsn, endpoint := os.Getenv("ARKA_E2E_DATABASE_URL"), os.Getenv("ARKA_TEST_S3_ENDPOINT")
	if dsn == "" || endpoint == "" {
		t.Skip("requires ARKA_E2E_DATABASE_URL and ARKA_TEST_S3_ENDPOINT")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	root, err := postgres.Open(ctx, dsn)
	mustOperations(t, err)
	t.Cleanup(root.Close)
	schema := fmt.Sprintf("v04_sc_%x", time.Now().UnixNano())
	_, err = root.Pool().Exec(ctx, "CREATE SCHEMA "+schema)
	mustOperations(t, err)
	t.Cleanup(func() {
		_, err := root.Pool().Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		mustOperations(t, err)
	})
	isolated, err := url.Parse(dsn)
	mustOperations(t, err)
	q := isolated.Query()
	q.Set("search_path", schema+",public")
	isolated.RawQuery = q.Encode()
	pg, err := postgres.Open(ctx, isolated.String())
	mustOperations(t, err)
	t.Cleanup(pg.Close)
	mustOperations(t, pg.Migrate(ctx))
	access, secret := os.Getenv("ARKA_TEST_S3_ACCESS_KEY"), os.Getenv("ARKA_TEST_S3_SECRET_KEY")
	if access == "" {
		access = "arka-rustfs"
	}
	if secret == "" {
		secret = "arka-rustfs-dev-password"
	}
	autoCreate := true
	config, err := json.Marshal(s3store.Config{Endpoint: endpoint, Region: "us-east-1", Bucket: "arka-v04-e2e", PathStyle: true, AccessKey: access, SecretKey: secret, AutoCreateBucket: &autoCreate})
	mustOperations(t, err)
	pool, err := pg.EnsureDefaultPool(ctx, domain.StoragePool{Name: "default", Driver: "s3", Config: config, IsDefault: true})
	mustOperations(t, err)
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("s3", s3store.Factory)
	blob, err := blobs.Build(ctx, pool.Driver, pool.Config)
	mustOperations(t, err)
	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	formats.MustRegister(apt.New())
	formats.MustRegister(rpm.New())
	for _, format := range additionalFormats {
		formats.MustRegister(format)
	}
	bus := events.NewBus()
	var kernel *core.Kernel
	svc := security.NewService(pg, pg, func(ctx context.Context, pool domain.PoolID) (spi.BlobStore, error) {
		return kernel.ResolveBlobStore(ctx, pool)
	}, bus)
	svc.SetSidecar(scanner)
	signer := signing.NewService(pg)
	kernel = core.NewKernel(core.KernelOptions{Store: pg, Formats: formats, Auth: auth.NewService(pg, "v04-supply-chain-e2e", time.Hour), Events: bus,
		BlobStores: blobs, DefaultPoolID: pool.ID, DefaultBlobStore: blob, DownloadGuard: svc, MetadataSigner: signer, Presign: core.PresignConfig{Enabled: true}})
	kernel.ConfigureStoredEgress(pg)
	t.Cleanup(func() { mustOperations(t, kernel.Shutdown(context.Background())) })
	svc.Attach(bus)
	mustOperations(t, kernel.BootstrapAdmin(ctx, "admin", "supply-chain-e2e-password"))
	worker := jobs.NewWorker(jobs.Options{Store: pg, SecurityScanner: svc, PollInterval: 20 * time.Millisecond, LeaseTTL: 5 * time.Second})
	worker.Start()
	t.Cleanup(func() { mustOperations(t, worker.Shutdown(context.Background())) })
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: kernel, Operations: pg, Security: pg, SecurityService: svc, SigningService: signer}).Handler())
	t.Cleanup(server.Close)
	cli := client.New(server.URL, "")
	login, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "supply-chain-e2e-password"})
	mustOperations(t, err)
	cli.Token = login.Token
	return ctx, pg, cli, server, blob
}
