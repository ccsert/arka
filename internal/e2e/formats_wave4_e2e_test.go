package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/alpine"
	"github.com/ccsert/arka/internal/formats/conda"
	"github.com/ccsert/arka/internal/formats/gitlfs"
	"github.com/ccsert/arka/internal/formats/ohpm"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/formats/terraform"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	s3store "github.com/ccsert/arka/internal/storage/s3"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

type wave4Case struct {
	migrationFormatCase
	path, metadata, denied, token string
	payload                       []byte
}

func wave4Fixtures(t *testing.T, namespace string) []wave4Case {
	t.Helper()
	const gitBatch = "objects/batch"
	const provider = "providers/example/demo/1.0.0/terraform-provider-demo_1.0.0_linux_amd64.zip"
	apk := append(migrationTarGzip(t, ".SIGN.RSA.fixture", "fixture signature"), migrationTarGzip(t, ".PKGINFO",
		"pkgname = demo\npkgver = 1.0-r0\narch = x86_64\npkgdesc = "+namespace+"\nsize = 13\ndepend = musl\n")...)
	apk = append(apk, migrationTarGzip(t, "usr/bin/demo", namespace)...)
	condaFile := buildZipFixture(t, "info/index.json", `{"name":"demo","version":"1.0","build":"0","subdir":"noarch","depends":["python >=3"],"license":"MIT"}`)
	terraformFile := buildZipFixture(t, "terraform-provider-demo", "fixture provider "+namespace)
	ohpmFile := migrationTarGzip(t, "package/oh-package.json5", `{"name":"@org/demo","version":"1.0.0","description":"`+namespace+`"}`)
	dartFile := migrationTarGzip(t, "pubspec.yaml", "name: demo\nversion: 1.0.0\ndescription: "+namespace+"\nenvironment:\n  sdk: '^3.0.0'\ndependencies:\n  collection: ^1.0.0\n")
	lfsFile := []byte("Git LFS fixture bytes " + namespace)
	oid := sha256Hex(lfsFile)
	packument := []byte(`{"name":"@org/demo","versions":{"1.0.0":{"name":"@org/demo","version":"1.0.0","dist":{"tarball":"https://nexus.invalid/@org/demo/-/demo-1.0.0.har"}}},"dist-tags":{"latest":"1.0.0"}}`)
	build := func(format, alias, rel, meta, denied, token string, body []byte, extra ...sourceMigrationAsset) wave4Case {
		assets := append([]sourceMigrationAsset{{path: rel, mediaType: "application/octet-stream", data: body}}, extra...)
		return wave4Case{migrationFormatCase: migrationFormatCase{format: format, rawFormat: alias, assets: assets}, path: rel, metadata: meta, denied: denied, token: token, payload: body}
	}
	generated := func(path string) sourceMigrationAsset {
		return sourceMigrationAsset{path: path, data: []byte("generated fixture"), generated: true}
	}
	return []wave4Case{
		build("alpine", "apk", "v3.20/main/x86_64/demo-1.0-r0.apk", "v3.20/main/x86_64/APKINDEX.tar.gz", "v3.20/main/x86_64/other-1.0-r0.apk", "P:demo", apk, generated("v3.20/main/x86_64/APKINDEX.tar.gz")),
		build("conda", "conda", "noarch/demo-1.0-0.conda", "noarch/repodata.json", "noarch/other-1.0-0.conda", "python >=3", condaFile, generated("noarch/repodata.json")),
		build("terraform", "terraform", provider, "v1/providers/example/demo/download", "modules/example/other/aws/1.0.0/other.zip", sha256Hex(terraformFile), terraformFile, generated("v1/providers/example/demo/versions")),
		build("ohpm", "ohpm", "@org/demo/-/demo-1.0.0.har", "@org/demo", "@org/other/-/other-1.0.0.har", "demo-1.0.0.har", ohpmFile, sourceMigrationAsset{path: "@org/demo", mediaType: "application/json", data: packument}),
		build("gitlfs", "gitlfs", "objects/"+oid, gitBatch, "objects/"+strings.Repeat("a", 64), "download", lfsFile),
		build("pub", "dart", "packages/demo/versions/1.0.0.tar.gz", "api/packages/demo", "packages/other/versions/1.0.0.tar.gz", "collection", dartFile, generated("api/packages/demo")),
	}
}

func newWave4Server(t *testing.T, f v10Fixture) (*httptest.Server, *client.Client, *core.Kernel) {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	bus := events.NewBus()
	blobs := spi.NewBlobStoreRegistry()
	blobs.MustRegister("s3", s3store.Factory)
	svc := security.NewService(f.store, f.store, nil, bus)
	kernel := core.NewKernel(core.KernelOptions{Store: f.store, Formats: f.kernel.Formats(), MigrationDrivers: f.kernel.MigrationDrivers(),
		Auth: f.auth, Events: bus, BaseURL: "http://" + server.Listener.Addr().String(), BlobStores: blobs, DefaultPoolID: f.pool.ID,
		DefaultBlobStore: f.blob, DownloadGuard: svc, Presign: core.PresignConfig{Enabled: true}})
	t.Cleanup(func() { mustV10(t, kernel.Shutdown(context.Background())) })
	server.Config.Handler = httpapi.NewServer(httpapi.ServerOptions{Kernel: kernel, Security: f.store, SecurityService: svc, Enterprise: f.store}).Handler()
	server.Start()
	t.Cleanup(server.Close)
	user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "wave4-admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	return server, client.New(server.URL, token), kernel
}

func TestLivePostgresRustFSWave4Formats(t *testing.T) {
	f := newV10Fixture(t, "arka-e2e-wave4", alpine.New(), conda.New(), terraform.New(), ohpm.New(), gitlfs.New(), pub.New())
	server, admin, kernel := newWave4Server(t, f)
	fixtures := wave4Fixtures(t, f.namespace)
	scoped, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "wave4-scoped", Role: domain.RoleMember})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(scoped)
	mustV10(t, err)
	matrix := make([]migrationFormatCase, 0, len(fixtures))
	for _, row := range fixtures {
		matrix = append(matrix, row.migrationFormatCase)
	}
	nexus, _ := serveNexusMigrationMatrix(t, matrix)
	source, err := admin.CreateMigrationSource(f.ctx, api.CreateMigrationSourceRequest{
		Name: "wave4-nexus", Driver: "nexus3", BaseURL: nexus.URL})
	mustV10(t, err)
	preflight, err := admin.PreflightMigrationSource(f.ctx, source.ID)
	mustV10(t, err)
	if preflight.SupportedCount != 6 {
		t.Fatalf("wave 4 preflight: %+v", preflight)
	}
	provision, err := admin.ProvisionFromMigrationSource(f.ctx, source.ID, api.ProvisionFromSourceRequest{Mode: "preserve_topology", NamePrefix: "wave4-migrated-"})
	mustV10(t, err)
	if provision.Created != 6 || provision.Failed != 0 {
		t.Fatalf("wave 4 provisioning: %+v", provision)
	}
	for _, row := range fixtures {
		t.Run(row.format, func(t *testing.T) {
			f.cleanupBlobs(t, row.payload)
			runWave4Protocol(t, f.ctx, server, admin, row, scoped.ID.String(), token)
			repo, err := f.store.GetRepositoryByName(f.ctx, "wave4-migrated-"+row.format)
			mustV10(t, err)
			request := api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: row.format, TargetRepoID: repo.ID.String()}
			job, err := admin.StartMigrationJob(f.ctx, request)
			mustV10(t, err)
			done := waitForMigrationJob(t, f.ctx, admin, job.ID)
			if done.Status != "completed" || done.FailedCount != 0 || done.ImportedCount < 1 {
				t.Fatalf("migration failed: %+v", done)
			}
			job, err = admin.StartMigrationJob(f.ctx, request)
			mustV10(t, err)
			again := waitForMigrationJob(t, f.ctx, admin, job.ID)
			if again.ImportedCount != 0 || again.FailedCount != 0 || again.SkippedCount != int64(len(row.assets)) {
				t.Fatalf("rerun was not idempotent: %+v", again)
			}
			parity, err := admin.VerifyMigrationParity(f.ctx, source.ID, api.VerifyMigrationRequest{
				SourceRepoName: row.format, TargetRepoID: repo.ID.String(), AllowExtraInArka: new(false), ShadowReadSample: 5})
			mustV10(t, err)
			if !parity.ReadyForCutover || parity.Matched == 0 || int64(parity.ShadowReadChecked) != parity.Matched || parity.ExtraInArkaCount != 0 {
				t.Fatalf("cutover parity: %+v", parity)
			}
			assertWave4Metadata(t, f.ctx, server, admin.Token, repo.Name, row)
			if driver, _ := kernel.Formats().Get(row.format); driver != nil {
				if _, ok := driver.(spi.RepositoryReindexer); ok {
					actor := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
					result, err := kernel.ReindexRepository(f.ctx, actor, repo.ID)
					mustV10(t, err)
					if result.ArtifactsIndexed != 1 {
						t.Fatalf("reindex: %+v", result)
					}
				}
			}
		})
	}
}

func wave4HTTP(t *testing.T, ctx context.Context, server *httptest.Server, token, method, path string, body []byte, headers http.Header, want int) (http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, server.URL+path, bytes.NewReader(body))
	mustV10(t, err)
	if headers != nil {
		req.Header = headers.Clone()
	}
	req.Header.Set("Authorization", "Bearer "+token)
	noRedirect := *server.Client()
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := noRedirect.Do(req)
	mustV10(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	mustV10(t, err)
	if res.StatusCode != want {
		t.Fatalf("%s %s returned %d, want %d: %s", method, path, res.StatusCode, want, data)
	}
	return res.Header, data
}

func batchWave4(row wave4Case) []byte {
	return fmt.Appendf(nil, `{"operation":"download","objects":[{"oid":%q,"size":%d}]}`, sha256Hex(row.payload), len(row.payload))
}

func assertWave4Metadata(t *testing.T, ctx context.Context, server *httptest.Server, token, repo string, row wave4Case) {
	t.Helper()
	method, rel, body := http.MethodGet, row.metadata, []byte(nil)
	switch row.format {
	case "terraform":
		rel = "v1/providers/example/demo/1.0.0/download/linux/amd64"
	case "gitlfs":
		method, body = http.MethodPost, batchWave4(row)
	}
	_, data := wave4HTTP(t, ctx, server, token, method, "/repository/"+repo+"/"+rel, body, nil, http.StatusOK)
	if row.format == "alpine" {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		mustV10(t, err)
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			mustV10(t, err)
			if h.Name == "APKINDEX" {
				data, err = io.ReadAll(tr)
				mustV10(t, err)
				break
			}
		}
	}
	if row.format == "conda" {
		var repodata struct {
			Packages map[string]struct{ Depends []string } `json:"packages.conda"`
		}
		mustV10(t, json.Unmarshal(data, &repodata))
		if deps := repodata.Packages["demo-1.0-0.conda"].Depends; len(deps) != 1 || deps[0] != row.token {
			t.Fatalf("invalid Conda dependencies: %v", deps)
		}
		return
	}
	if !bytes.Contains(data, []byte(row.token)) {
		t.Fatalf("metadata missing %q: %s", row.token, data)
	}
	if row.format == "pub" || row.format == "ohpm" || row.format == "gitlfs" || row.format == "terraform" {
		if !bytes.Contains(data, []byte(server.URL+"/repository/"+repo+"/")) {
			t.Fatalf("metadata URL not rewritten: %s", data)
		}
	}
}

func runWave4Protocol(t *testing.T, ctx context.Context, server *httptest.Server, admin *client.Client, row wave4Case, userID, token string) {
	t.Helper()
	create := func(req api.CreateRepositoryRequest) api.Repository {
		req.Format = row.format
		repo, err := admin.CreateRepository(ctx, req)
		mustV10(t, err)
		return repo
	}
	hosted := create(api.CreateRepositoryRequest{Name: "wave4-" + row.format, Type: "hosted"})
	base := "/repository/" + hosted.Name + "/"
	status := http.StatusCreated
	if row.format == "gitlfs" {
		status = http.StatusOK
	}
	wave4HTTP(t, ctx, server, admin.Token, http.MethodPut, base+row.path, row.payload, nil, status)
	assertWave4Metadata(t, ctx, server, admin.Token, hosted.Name, row)
	signed, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, base+row.path, nil, nil, http.StatusFound)
	if loc := signed.Get("Location"); !strings.Contains(loc, "X-Amz-Signature=") {
		t.Fatalf("missing RustFS signature: %s", loc)
	}
	head, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodHead, base+row.path, nil, nil, http.StatusOK)
	if etag := head.Get("ETag"); etag == "" {
		t.Fatal("missing asset ETag")
	}
	wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, base+row.path, nil, http.Header{"If-None-Match": {head.Get("ETag")}}, http.StatusNotModified)
	_, data := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, base+row.path, nil, http.Header{"Range": {"bytes=0-3"}}, http.StatusPartialContent)
	if !bytes.Equal(data, row.payload[:4]) {
		t.Fatal("range content differs")
	}
	grantPath := row.path
	if row.format == "gitlfs" {
		oid := sha256Hex(row.payload)
		// The logical coordinate also matches the shallow public route.
		grantPath = oid
	}
	_, err := admin.UpsertRepositoryGrant(ctx, hosted.ID, api.UpsertGrantRequest{UserID: userID, Permission: "read", PathPrefix: grantPath})
	mustV10(t, err)
	wave4HTTP(t, ctx, server, token, http.MethodHead, base+row.path, nil, nil, http.StatusOK)
	wave4HTTP(t, ctx, server, token, http.MethodHead, base+row.denied, nil, nil, http.StatusForbidden)
	wave4HTTP(t, ctx, server, token, http.MethodPut, base+row.path, row.payload, nil, http.StatusForbidden)
	if row.format == "gitlfs" {
		body := fmt.Appendf(nil, `{"operation":"download","objects":[{"oid":%q,"size":%d},{"oid":%q,"size":0}]}`,
			sha256Hex(row.payload), len(row.payload), strings.TrimPrefix(row.denied, "objects/"))
		_, result := wave4HTTP(t, ctx, server, token, http.MethodPost, base+row.metadata, body, nil, http.StatusOK)
		if !bytes.Contains(result, []byte(`"download"`)) || !bytes.Contains(result, []byte(`"code":403`)) {
			t.Fatalf("scoped LFS batch: %s", result)
		}
	}

	proxy := create(api.CreateRepositoryRequest{Name: hosted.Name + "-proxy", Type: "proxy", Upstream: &api.UpstreamConfigInput{
		URL: server.URL + strings.TrimSuffix(base, "/"), BearerToken: admin.Token, MetadataCacheTTLSec: 1, CacheTTLSeconds: 3600}})
	// The first proxy request is made without presigning at the upstream so the
	// test goes through upstream HTTP bytes and independently verifies proxy 302.
	_, err = admin.UpsertRepositorySecurityPolicy(ctx, hosted.ID, api.UpsertSecurityPolicyRequest{QuarantineEnabled: true})
	mustV10(t, err)
	assertWave4Metadata(t, ctx, server, admin.Token, proxy.Name, row)
	proxyBase := "/repository/" + proxy.Name + "/"
	if row.format == "terraform" {
		const moduleArchive = "modules/example/demo/aws/1.2.0/demo.zip"
		const moduleDownload = "v1/modules/example/demo/aws/1.2.0/download"
		wave4HTTP(t, ctx, server, admin.Token, http.MethodPut, base+moduleArchive, row.payload, nil, http.StatusCreated)
		h, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, proxyBase+moduleDownload, nil, nil, http.StatusNoContent)
		if h.Get("X-Terraform-Get") != server.URL+proxyBase+moduleArchive {
			t.Fatalf("proxy module archive location: %v", h)
		}
		_, got := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, proxyBase+moduleArchive, nil,
			http.Header{"Range": {"bytes=0-3"}}, http.StatusPartialContent)
		if !bytes.Equal(got, row.payload[:4]) {
			t.Fatal("proxy module archive bytes differ")
		}
	}

	_, download := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, proxyBase+row.path, nil, http.Header{"Range": {"bytes=0-3"}}, http.StatusPartialContent)
	if !bytes.Equal(download, row.payload[:4]) {
		t.Fatal("proxy cached bytes differ")
	}
	wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, proxyBase+row.path, nil, nil, http.StatusFound)

	group := create(api.CreateRepositoryRequest{Name: hosted.Name + "-group", Type: "group", MemberIDs: []string{hosted.ID, proxy.ID}})
	groupBase := "/repository/" + group.Name + "/"
	assertWave4Metadata(t, ctx, server, admin.Token, group.Name, row)
	_, fromGroup := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, groupBase+row.path, nil, nil, http.StatusOK)
	if !bytes.Equal(fromGroup, row.payload) {
		t.Fatal("group precedence or payload differs")
	}

	_, err = admin.UpsertRepositorySecurityPolicy(ctx, hosted.ID, api.UpsertSecurityPolicyRequest{QuarantineEnabled: true, BlockUnscanned: true})
	mustV10(t, err)
	for _, root := range []string{base, groupBase} {
		h, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, root+row.path, nil, http.Header{"If-None-Match": {"*"}}, http.StatusForbidden)
		if h.Get("Location") != "" || h.Get("X-Arka-Error-Code") != "quarantined" {
			t.Fatalf("unsafe quarantine response: %v", h)
		}
	}
	switch row.format {
	case "gitlfs":
		_, body := wave4HTTP(t, ctx, server, admin.Token, http.MethodPost, groupBase+row.metadata, batchWave4(row), nil, http.StatusOK)
		if !bytes.Contains(body, []byte(`"code":403`)) || bytes.Contains(body, []byte(`"actions"`)) {
			t.Fatalf("quarantined LFS batch: %s", body)
		}
	case "terraform":
		h, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, groupBase+"v1/providers/example/demo/1.0.0/download/linux/amd64", nil, nil, http.StatusForbidden)
		if h.Get("X-Terraform-Get") != "" {
			t.Fatal("quarantined location leaked")
		}
	case "ohpm", "pub":
		wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, base+row.metadata, nil, nil, http.StatusNotFound)
	case "conda":
		_, body := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, base+row.metadata, nil, nil, http.StatusOK)
		if bytes.Contains(body, []byte("demo-1.0-0.conda")) {
			t.Fatalf("quarantined package in repodata: %s", body)
		}
	}
}
