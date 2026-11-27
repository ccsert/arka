package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/cargo"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/migration/nexus3"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresNineFormatsAndRealClientProtocolsE2E(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("ARKA_E2E_DATABASE_URL"))
	if dbURL == "" {
		t.Skip("set ARKA_E2E_DATABASE_URL to run live PostgreSQL E2E suite")
	}

	ctx := context.Background()
	pgStore, err := postgres.Open(ctx, dbURL)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer pgStore.Close()

	if err := pgStore.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	_, err = pgStore.Pool().Exec(ctx, `
		TRUNCATE TABLE webhook_deliveries, webhooks, retention_policies, oidc_providers,
		               audit_events, migration_jobs, migration_sources, assets, artifacts, blobs,
		               repository_grants, group_members, repositories, api_tokens, users, storage_pools CASCADE
	`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}

	fsCfg, _ := json.Marshal(fsstore.Config{RootDir: t.TempDir()})
	pool, err := pgStore.EnsureDefaultPool(ctx, domain.StoragePool{
		Name: "default", Driver: "fs", Config: fsCfg, IsDefault: true,
	})
	if err != nil {
		t.Fatalf("ensure default pool: %v", err)
	}
	blobReg := spi.NewBlobStoreRegistry()
	blobReg.MustRegister("fs", fsstore.Factory)
	bs, err := blobReg.Build(ctx, pool.Driver, pool.Config)
	if err != nil {
		t.Fatalf("build blob store: %v", err)
	}

	fmtReg := spi.NewFormatRegistry()
	fmtReg.MustRegister(raw.New())
	fmtReg.MustRegister(maven.New())
	fmtReg.MustRegister(npm.New())
	fmtReg.MustRegister(pypi.New())
	fmtReg.MustRegister(oci.New())
	fmtReg.MustRegister(golang.New())
	fmtReg.MustRegister(cargo.New())
	fmtReg.MustRegister(helm.New())
	fmtReg.MustRegister(conan.New())

	migReg := spi.NewMigrationSourceRegistry()
	migReg.MustRegister(nexus3.New())

	authSvc := auth.NewService(pgStore, "e2e-wave2-key", time.Hour)
	bus := events.NewBus()
	kernel := core.NewKernel(core.KernelOptions{
		Store:            pgStore,
		Formats:          fmtReg,
		BlobStores:       blobReg,
		MigrationDrivers: migReg,
		Auth:             authSvc,
		Events:           bus,
		BaseURL:          "http://arka.local",
		DefaultPoolID:    pool.ID,
		DefaultBlobStore: bs,
	})
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = kernel.Shutdown(shutCtx)
	}()

	if err := kernel.BootstrapAdmin(ctx, "admin", "wave2-secret-pass"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}

	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{
		Kernel:     kernel,
		Enterprise: pgStore,
	}).Handler())
	defer srv.Close()

	cli := client.New(srv.URL, "")
	loginRes, err := cli.Login(ctx, api.LoginRequest{Username: "admin", Password: "wave2-secret-pass"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	cli.Token = loginRes.Token

	// 1. Verify all 9 format plugins registered dynamically.
	fmts, err := cli.ListFormats(ctx)
	if err != nil || len(fmts.Items) != 9 {
		t.Fatalf("expected 9 registered formats, got %d (%v)", len(fmts.Items), err)
	}

	// 2. Docker / OCI standard Bearer token handshake (/v2/ -> 401 Bearer -> /v2/token -> 200)
	v2Unauth, err := http.Get(srv.URL + "/v2/")
	if err != nil || v2Unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on /v2/, got %v (%v)", v2Unauth, err)
	}
	if !strings.Contains(v2Unauth.Header.Get("WWW-Authenticate"), `/v2/token`) {
		t.Fatalf("expected Bearer realm /v2/token, got %q", v2Unauth.Header.Get("WWW-Authenticate"))
	}
	_ = v2Unauth.Body.Close()

	tokReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v2/token?service=arka", nil)
	tokReq.SetBasicAuth("admin", "wave2-secret-pass")
	tokResp, err := http.DefaultClient.Do(tokReq)
	if err != nil || tokResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v2/token failed: %v (%v)", tokResp, err)
	}
	var dockerTok struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&dockerTok)
	_ = tokResp.Body.Close()
	if dockerTok.Token == "" {
		t.Fatal("expected non-empty docker bearer token")
	}

	v2AuthReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v2/", nil)
	v2AuthReq.Header.Set("Authorization", "Bearer "+dockerTok.Token)
	v2AuthResp, err := http.DefaultClient.Do(v2AuthReq)
	if err != nil || v2AuthResp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated /v2/ failed: %v (%v)", v2AuthResp, err)
	}
	_ = v2AuthResp.Body.Close()

	// 3. Maven automatic maven-metadata.xml generation
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "mvn-meta", Format: "maven", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create mvn-meta: %v", err)
	}
	for _, ver := range []string{"1.0.0", "1.1.0"} {
		if err := cli.UploadAsset(ctx, "mvn-meta", "com/acme/lib/"+ver+"/lib-"+ver+".jar", strings.NewReader("jar-"+ver), "application/java-archive"); err != nil {
			t.Fatalf("upload maven %s: %v", ver, err)
		}
	}
	metaResp, err := http.Get(srv.URL + "/repository/mvn-meta/com/acme/lib/maven-metadata.xml")
	if err != nil || metaResp.StatusCode != http.StatusOK {
		t.Fatalf("GET maven-metadata.xml failed: %v (%v)", metaResp, err)
	}
	metaXML, _ := io.ReadAll(metaResp.Body)
	_ = metaResp.Body.Close()
	if !strings.Contains(string(metaXML), "<release>1.1.0</release>") || !strings.Contains(string(metaXML), "<version>1.0.0</version>") {
		t.Fatalf("unexpected generated maven-metadata.xml: %s", string(metaXML))
	}

	// 4. npm /-/whoami & /-/ping
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "npm-cli", Format: "npm", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create npm-cli: %v", err)
	}
	whoReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/repository/npm-cli/-/whoami", nil)
	whoReq.Header.Set("Authorization", "Bearer "+cli.Token)
	whoResp, err := http.DefaultClient.Do(whoReq)
	if err != nil || whoResp.StatusCode != http.StatusOK {
		t.Fatalf("npm whoami failed: %v (%v)", whoResp, err)
	}
	whoBody, _ := io.ReadAll(whoResp.Body)
	_ = whoResp.Body.Close()
	if !strings.Contains(string(whoBody), `"admin"`) {
		t.Fatalf("unexpected whoami response: %s", string(whoBody))
	}

	// 5. Go Module Proxy (go)
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "go-hosted", Format: "go", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create go-hosted: %v", err)
	}
	if err := cli.UploadAsset(ctx, "go-hosted", "example.com/demo/@v/v1.0.0.info", strings.NewReader(`{"Version":"v1.0.0","Time":"2026-11-24T00:00:00Z"}`), "application/json"); err != nil {
		t.Fatalf("upload go .info: %v", err)
	}
	goListResp, err := http.Get(srv.URL + "/repository/go-hosted/example.com/demo/@v/list")
	if err != nil || goListResp.StatusCode != http.StatusOK {
		t.Fatalf("go @v/list failed: %v (%v)", goListResp, err)
	}
	goListBody, _ := io.ReadAll(goListResp.Body)
	_ = goListResp.Body.Close()
	if strings.TrimSpace(string(goListBody)) != "v1.0.0" {
		t.Fatalf("unexpected go @v/list: %q", string(goListBody))
	}

	// 6. Cargo Sparse Registry (cargo)
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "cargo-hosted", Format: "cargo", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create cargo-hosted: %v", err)
	}
	metaJSON := []byte(`{"name":"demo-crate","vers":"0.1.0","deps":[]}`)
	crateBytes := []byte("fake-crate-tarball")
	var frame bytes.Buffer
	_ = binary.Write(&frame, binary.LittleEndian, uint32(len(metaJSON)))
	frame.Write(metaJSON)
	_ = binary.Write(&frame, binary.LittleEndian, uint32(len(crateBytes)))
	frame.Write(crateBytes)

	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/v1/tokens", strings.NewReader(`{"name":"cargo-native-client"}`))
	if err != nil {
		t.Fatal(err)
	}
	tokenReq.Header.Set("Authorization", "Bearer "+cli.Token)
	tokenReq.Header.Set("Content-Type", "application/json")
	tokenResp, err := http.DefaultClient.Do(tokenReq)
	if err != nil {
		t.Fatal(err)
	}
	var cargoToken api.CreateAPITokenResponse
	decodeErr := json.NewDecoder(tokenResp.Body).Decode(&cargoToken)
	_ = tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusCreated || decodeErr != nil || cargoToken.Plaintext == "" {
		t.Fatalf("create Cargo API token: status=%d, decode=%v", tokenResp.StatusCode, decodeErr)
	}
	cargoReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, srv.URL+"/repository/cargo-hosted/api/v1/crates/new", &frame)
	cargoReq.Header.Set("Authorization", cargoToken.Plaintext)
	cargoResp, err := http.DefaultClient.Do(cargoReq)
	if err != nil || cargoResp.StatusCode != http.StatusOK {
		t.Fatalf("cargo publish failed: %v (%v)", cargoResp, err)
	}
	_ = cargoResp.Body.Close()

	sparseResp, err := http.Get(srv.URL + "/repository/cargo-hosted/de/mo/demo-crate")
	if err != nil || sparseResp.StatusCode != http.StatusOK {
		t.Fatalf("cargo sparse index GET failed: %v (%v)", sparseResp, err)
	}
	sparseBody, _ := io.ReadAll(sparseResp.Body)
	_ = sparseResp.Body.Close()
	if !strings.Contains(string(sparseBody), `"vers":"0.1.0"`) {
		t.Fatalf("unexpected cargo sparse index: %s", string(sparseBody))
	}

	// 7. Helm Charts (helm)
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "helm-hosted", Format: "helm", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create helm-hosted: %v", err)
	}
	chartTGZ := buildChartTGZ(t, "webapp", "1.2.0")
	if err := cli.UploadAsset(ctx, "helm-hosted", "charts/webapp-1.2.0.tgz", bytes.NewReader(chartTGZ), "application/gzip"); err != nil {
		t.Fatalf("upload helm chart: %v", err)
	}
	helmIdxResp, err := http.Get(srv.URL + "/repository/helm-hosted/index.yaml")
	if err != nil || helmIdxResp.StatusCode != http.StatusOK {
		t.Fatalf("helm index.yaml failed: %v (%v)", helmIdxResp, err)
	}
	helmIdxBody, _ := io.ReadAll(helmIdxResp.Body)
	_ = helmIdxResp.Body.Close()
	if !strings.Contains(string(helmIdxBody), "webapp:") || !strings.Contains(string(helmIdxBody), "1.2.0") {
		t.Fatalf("unexpected helm index.yaml: %s", string(helmIdxBody))
	}

	// 8. Conan v2 (conan)
	_, err = cli.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "conan-hosted", Format: "conan", Type: "hosted", AnonymousRead: true,
	})
	if err != nil {
		t.Fatalf("create conan-hosted: %v", err)
	}
	pingResp, err := http.Get(srv.URL + "/repository/conan-hosted/v2/ping")
	if err != nil || pingResp.StatusCode != http.StatusOK || !strings.Contains(pingResp.Header.Get("X-Conan-Server-Capabilities"), "revisions") {
		t.Fatalf("conan v2/ping failed: %v (%v)", pingResp, err)
	}
	_ = pingResp.Body.Close()

	conanAuthURL := srv.URL + "/repository/conan-hosted/v2/users/"
	conanLogin, err := http.NewRequestWithContext(ctx, http.MethodGet, conanAuthURL+"authenticate", nil)
	if err != nil {
		t.Fatal(err)
	}
	conanLogin.SetBasicAuth("admin", cargoToken.Plaintext)
	conanLoginResp, err := http.DefaultClient.Do(conanLogin)
	if err != nil {
		t.Fatal(err)
	}
	conanToken, readErr := io.ReadAll(conanLoginResp.Body)
	_ = conanLoginResp.Body.Close()
	if conanLoginResp.StatusCode != http.StatusOK || readErr != nil ||
		!strings.HasPrefix(string(conanToken), "arka1.") || conanLoginResp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Conan login did not return a session: status=%d, read=%v", conanLoginResp.StatusCode, readErr)
	}
	conanCheck, err := http.NewRequestWithContext(ctx, http.MethodGet, conanAuthURL+"check_credentials", nil)
	if err != nil {
		t.Fatal(err)
	}
	conanCheck.Header.Set("Authorization", "Bearer "+string(conanToken))
	conanCheckResp, err := http.DefaultClient.Do(conanCheck)
	if err != nil {
		t.Fatal(err)
	}
	_ = conanCheckResp.Body.Close()
	if conanCheckResp.StatusCode != http.StatusOK {
		t.Fatalf("Conan check_credentials: %d", conanCheckResp.StatusCode)
	}

	conanPath := "v2/conans/zlib/1.3.1/_/_/revisions/rrev1/files/conanfile.py"
	if err := cli.UploadAsset(ctx, "conan-hosted", conanPath, strings.NewReader("class ZlibConan: pass\n"), "text/x-python"); err != nil {
		t.Fatalf("upload conanfile.py: %v", err)
	}
	searchResp, err := http.Get(srv.URL + "/repository/conan-hosted/v2/conans/search?q=zlib")
	if err != nil || searchResp.StatusCode != http.StatusOK {
		t.Fatalf("conan search failed: %v (%v)", searchResp, err)
	}
	searchBody, _ := io.ReadAll(searchResp.Body)
	_ = searchResp.Body.Close()
	if !strings.Contains(string(searchBody), "zlib/1.3.1") {
		t.Fatalf("unexpected conan search result: %s", string(searchBody))
	}
}

func buildChartTGZ(t *testing.T, name, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	chartYAML := []byte("apiVersion: v2\nname: " + name + "\nversion: " + version + "\ndescription: Demo chart\n")
	hdr := &tar.Header{
		Name: name + "/Chart.yaml",
		Mode: 0o644,
		Size: int64(len(chartYAML)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write(chartYAML); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	_ = tw.Close()
	_ = gw.Close()
	return buf.Bytes()
}
