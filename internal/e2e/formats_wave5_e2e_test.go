package e2e

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/ansible"
	"github.com/ccsert/arka/internal/formats/cocoapods"
	"github.com/ccsert/arka/internal/formats/cran"
	"github.com/ccsert/arka/internal/formats/hex"
	"github.com/ccsert/arka/internal/formats/swift"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

type wave5Format struct {
	format, alias, index, detail, denied, scope string
	binary, upload                              func(string) string
	archive                                     func(string, string) []byte
	emptyIndexStatus                            int
}

func wave5Cases(t *testing.T) []wave5Format {
	return []wave5Format{
		{format: "swift", alias: "swift", index: "org/demo", detail: "org/demo/1.0.0/Package.swift", denied: "org/other/1.0.0.zip", scope: "org/demo",
			binary: func(v string) string { return "org/demo/" + v + ".zip" }, upload: func(v string) string { return "org/demo/" + v },
			archive: func(v, marker string) []byte { return buildZipFixture(t, "demo/Package.swift", "// "+v+" "+marker) }, emptyIndexStatus: http.StatusNotFound},
		{format: "cocoapods", alias: "cocoapods", index: "all_pods_versions_f_0_2.txt", detail: "Specs/f/0/2/Demo/1.0.0/Demo.podspec.json", denied: "pods/Other/1.0.0/Other.zip", scope: "Demo",
			binary: func(v string) string { return "pods/Demo/" + v + "/Demo.zip" }, upload: func(v string) string { return "pods/Demo/" + v + "/Demo.zip" },
			archive: func(v, marker string) []byte {
				return buildZipFixture(t, "Demo.podspec.json", fmt.Sprintf(`{"name":"Demo","version":%q,"summary":%q}`, v, marker))
			}, emptyIndexStatus: http.StatusOK},
		{format: "cran", alias: "r", index: "src/contrib/PACKAGES", denied: "src/contrib/other_1.0.0.tar.gz", scope: "demo",
			binary: func(v string) string { return "src/contrib/demo_" + v + ".tar.gz" }, upload: func(v string) string { return "demo_" + v + ".tar.gz" },
			archive: func(v, marker string) []byte {
				return migrationTarGzip(t, "demo/DESCRIPTION", "Package: demo\nVersion: "+v+"\nImports: stats,\n utils\nLicense: MIT\nNeedsCompilation: no\nDescription: "+marker+"\n")
			}, emptyIndexStatus: http.StatusOK},
		{format: "ansible", alias: "ansible", index: "api/v3/collections/org/demo/versions/", detail: "api/v3/collections/org/demo/versions/1.0.0/", denied: "artifacts/org-other-1.0.0.tar.gz", scope: "org/demo",
			binary: func(v string) string { return "artifacts/org-demo-" + v + ".tar.gz" }, upload: func(v string) string { return "artifacts/org-demo-" + v + ".tar.gz" },
			archive: func(v, marker string) []byte {
				return migrationTarGzip(t, "MANIFEST.json", fmt.Sprintf(`{"collection_info":{"namespace":"org","name":"demo","version":%q,"description":%q,"dependencies":{"org.other":">=1.0.0"}}}`, v, marker))
			}, emptyIndexStatus: http.StatusOK},
		{format: "hex", alias: "hex", index: "api/packages/demo", detail: "api/packages/demo/releases/1.0.0", denied: "tarballs/other-1.0.0.tar", scope: "demo",
			binary: func(v string) string { return "tarballs/demo-" + v + ".tar" }, upload: func(v string) string { return "tarballs/demo-" + v + ".tar" },
			archive: func(v, marker string) []byte { return wave5HexArchive(t, v, marker) }, emptyIndexStatus: http.StatusNotFound},
	}
}

func wave5HexArchive(t *testing.T, version, marker string) []byte {
	t.Helper()
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"VERSION", []byte("3")},
		{"metadata.config", fmt.Appendf(nil, `{<<"name">>,<<"demo">>}.
{<<"version">>,<<%q>>}.
{<<"description">>,<<%q>>}.
{<<"licenses">>,[<<"MIT">>]}.
{<<"requirements">>,[{<<"dep">>,[{<<"requirement">>,<<"~> 1.0">>},{<<"optional">>,false}]}]}.
`, version, marker)},
		{"contents.tar.gz", migrationTarGzip(t, "lib/demo.ex", marker)},
	} {
		mustV10(t, tw.WriteHeader(&tar.Header{Name: file.name, Mode: 0600, Size: int64(len(file.data))}))
		_, err := tw.Write(file.data)
		mustV10(t, err)
	}
	mustV10(t, tw.Close())
	return out.Bytes()
}

func TestLivePostgresRustFSWave5Formats(t *testing.T) {
	f := newV10Fixture(t, "arka-e2e-wave5", swift.New(), cocoapods.New(), cran.New(), ansible.New(), hex.New())
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	mustV10(t, err)
	keyPath := filepath.Join(t.TempDir(), "hex-signing-key.pem")
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	mustV10(t, os.WriteFile(keyPath, keyPEM, 0600))
	t.Setenv("ARKA_HEX_SIGNING_KEY_FILE", keyPath)

	server, admin, kernel := newWave4Server(t, f)
	scoped, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "wave5-scoped", Role: domain.RoleMember})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(scoped)
	mustV10(t, err)
	rows := wave5Cases(t)
	matrix := make([]migrationFormatCase, 0, len(rows))
	payloads := map[string][]byte{}
	for _, row := range rows {
		payload := row.archive("1.0.0", f.namespace)
		payloads[row.format] = payload
		matrix = append(matrix, migrationFormatCase{format: row.format, rawFormat: row.alias, assets: []sourceMigrationAsset{
			{path: row.binary("1.0.0"), mediaType: "application/octet-stream", data: payload},
			{path: row.index, mediaType: "text/plain", data: []byte("generated fixture"), generated: true},
		}})
	}
	nexus, _ := serveNexusMigrationMatrix(t, matrix)
	src, err := admin.CreateMigrationSource(f.ctx, api.CreateMigrationSourceRequest{Name: "wave5-nexus", Driver: "nexus3", BaseURL: nexus.URL})
	mustV10(t, err)
	preflight, err := admin.PreflightMigrationSource(f.ctx, src.ID)
	mustV10(t, err)
	if preflight.SupportedCount != 5 {
		t.Fatalf("Wave 5 preflight: %+v", preflight)
	}
	provision, err := admin.ProvisionFromMigrationSource(f.ctx, src.ID, api.ProvisionFromSourceRequest{Mode: "preserve_topology", NamePrefix: "migrated-"})
	mustV10(t, err)
	if provision.Created != 5 || provision.Failed != 0 {
		t.Fatalf("Wave 5 provisioning: %+v", provision)
	}
	for _, row := range rows {
		t.Run(row.format, func(t *testing.T) {
			payload := payloads[row.format]
			duplicate, second := row.archive("1.0.0", f.namespace+" upstream"), row.archive("2.0.0", f.namespace)
			f.cleanupBlobs(t, payload, duplicate, second)
			runWave5Protocol(t, f.ctx, server, admin, row, payload, duplicate, second, scoped.ID.String(), token)
			repo, err := f.store.GetRepositoryByName(f.ctx, "migrated-"+row.format)
			mustV10(t, err)
			request := api.StartMigrationJobRequest{SourceID: src.ID, SourceRepoName: row.format, TargetRepoID: repo.ID.String()}
			for _, wantImported := range []int64{1, 0} {
				job, err := admin.StartMigrationJob(f.ctx, request)
				mustV10(t, err)
				final := waitForMigrationJob(t, f.ctx, admin, job.ID)
				if final.Status != "completed" || final.FailedCount != 0 || final.ImportedCount != wantImported {
					t.Fatalf("migration result: %+v", final)
				}
			}
			parity, err := admin.VerifyMigrationParity(f.ctx, src.ID, api.VerifyMigrationRequest{SourceRepoName: row.format, TargetRepoID: repo.ID.String(), AllowExtraInArka: new(false), ShadowReadSample: 5})
			mustV10(t, err)
			if !parity.ReadyForCutover || parity.Matched != 1 || parity.ShadowReadChecked != 1 || parity.ExtraInArkaCount != 0 {
				t.Fatalf("strict cutover parity: %+v", parity)
			}
			_, index := wave4HTTP(t, f.ctx, server, admin.Token, http.MethodGet, "/repository/"+repo.Name+"/"+row.index, nil, nil, http.StatusOK)
			if !bytes.Contains(index, []byte("1.0.0")) {
				t.Fatalf("migrated index: %s", index)
			}
			driver, _ := kernel.Formats().Get(row.format)
			if _, ok := driver.(spi.RepositoryReindexer); ok {
				companion := map[string]string{
					"cocoapods": row.detail,
					"cran":      row.binary("1.0.0") + ".description.json",
					"hex":       row.binary("1.0.0") + ".json",
				}[row.format]
				if companion == "" {
					t.Fatal("missing repair fixture for reindex support")
				}
				mustV10(t, f.store.DeleteAssetByPath(f.ctx, repo.ID, companion))
				result, err := kernel.ReindexRepository(f.ctx, domain.Principal{Authenticated: true, Role: domain.RoleAdmin}, repo.ID)
				mustV10(t, err)
				if result.ArtifactsIndexed != 1 || result.MetadataUpdated != 1 {
					t.Fatalf("reindex: %+v", result)
				}
			}
		})
	}
}

func runWave5Protocol(t *testing.T, ctx context.Context, server *httptest.Server, admin *client.Client, row wave5Format, payload, duplicate, second []byte, userID, token string) {
	t.Helper()
	create := func(input api.CreateRepositoryRequest) api.Repository {
		t.Helper()
		input.Format = row.format
		r, err := admin.CreateRepository(ctx, input)
		mustV10(t, err)
		return r
	}
	hosted := create(api.CreateRepositoryRequest{Name: "wave5-" + row.format, Type: "hosted"})
	upstream := create(api.CreateRepositoryRequest{Name: hosted.Name + "-upstream", Type: "hosted"})
	base, upBase := "/repository/"+hosted.Name+"/", "/repository/"+upstream.Name+"/"
	put := func(root, version string, payload []byte) {
		t.Helper()
		wave4HTTP(t, ctx, server, admin.Token, http.MethodPut, root+row.upload(version), payload, nil, http.StatusCreated)
	}
	put(base, "1.0.0", payload)
	put(upBase, "1.0.0", duplicate)
	put(upBase, "2.0.0", second)
	// Force the upstream to stream rather than redirect so proxy byte storage and
	// the subsequent proxy redirect are verified independently.
	_, err := admin.UpsertRepositorySecurityPolicy(ctx, upstream.ID, api.UpsertSecurityPolicyRequest{QuarantineEnabled: true})
	mustV10(t, err)
	proxy := create(api.CreateRepositoryRequest{Name: hosted.Name + "-proxy", Type: "proxy", Upstream: &api.UpstreamConfigInput{
		URL: server.URL + strings.TrimSuffix(upBase, "/"), BearerToken: admin.Token, MetadataCacheTTLSec: 1, CacheTTLSeconds: 3600,
	}})
	group := create(api.CreateRepositoryRequest{Name: hosted.Name + "-group", Type: "group", MemberIDs: []string{hosted.ID, proxy.ID}})
	proxyBase, groupBase := "/repository/"+proxy.Name+"/", "/repository/"+group.Name+"/"
	for _, root := range []string{base, proxyBase, groupBase} {
		_, index := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, root+row.index, nil, nil, http.StatusOK)
		if !bytes.Contains(index, []byte("1.0.0")) || (root != base && !bytes.Contains(index, []byte("2.0.0"))) ||
			bytes.Contains(index, []byte(upBase)) {
			t.Fatalf("index at %s: %s", root, index)
		}
		if row.detail != "" {
			_, detail := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, root+row.detail, nil, nil, http.StatusOK)
			if !bytes.Contains(detail, []byte("1.0.0")) || bytes.Contains(detail, []byte(upBase)) {
				t.Fatalf("detail at %s: %s", root, detail)
			}
		}
		binary := root + row.binary("1.0.0")
		head, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodHead, binary, nil, nil, http.StatusOK)
		h, part := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, binary, nil, http.Header{"Range": {"bytes=0-15"}}, http.StatusPartialContent)
		want := payload
		if root == proxyBase {
			want = duplicate
		}
		if head.Get("ETag") != `"`+sha256Hex(want)+`"` || !bytes.Equal(part, want[:16]) || h.Get("Content-Range") == "" {
			t.Fatalf("wrong member bytes or range headers: %s %+v", binary, h)
		}
		if row.format == "swift" && (h.Get("Digest") == "" || h.Get("Content-Version") != "1") {
			t.Fatalf("Swift headers: %v", h)
		}
		wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, binary, nil, http.Header{"If-None-Match": {head.Get("ETag")}}, http.StatusNotModified)
		redirect, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, binary, nil, nil, http.StatusFound)
		if !strings.Contains(redirect.Get("Location"), "X-Amz-Signature=") {
			t.Fatalf("missing RustFS signature: %v", redirect)
		}
	}
	_, err = admin.UpsertRepositoryGrant(ctx, hosted.ID, api.UpsertGrantRequest{UserID: userID, Permission: "read", PathPrefix: row.scope})
	mustV10(t, err)
	wave4HTTP(t, ctx, server, token, http.MethodHead, base+row.binary("1.0.0"), nil, nil, http.StatusOK)
	wave4HTTP(t, ctx, server, token, http.MethodHead, base+row.denied, nil, nil, http.StatusForbidden)
	wave4HTTP(t, ctx, server, token, http.MethodPut, base+row.upload("1.0.0"), payload, nil, http.StatusForbidden)
	_, err = admin.UpsertRepositoryGrant(ctx, group.ID, api.UpsertGrantRequest{UserID: userID, Permission: "read", PathPrefix: row.scope})
	mustV10(t, err)
	for _, root := range []string{base, groupBase} {
		_, index := wave4HTTP(t, ctx, server, token, http.MethodGet, root+row.index, nil, nil, http.StatusOK)
		if !bytes.Contains(index, []byte("1.0.0")) || bytes.Contains(index, []byte("2.0.0")) {
			t.Fatalf("scoped index at %s: %s", root, index)
		}
	}
	wave5Publish(t, ctx, server, admin.Token, base, row, payload)
	block := func(repo api.Repository) {
		t.Helper()
		_, err := admin.UpsertRepositorySecurityPolicy(ctx, repo.ID, api.UpsertSecurityPolicyRequest{QuarantineEnabled: true, BlockUnscanned: true})
		mustV10(t, err)
	}
	block(hosted)
	for _, root := range []string{base, groupBase} {
		h, _ := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, root+row.binary("1.0.0"), nil, http.Header{"If-None-Match": {"*"}}, http.StatusForbidden)
		if h.Get("Location") != "" || h.Get("X-Arka-Error-Code") != "quarantined" {
			t.Fatalf("quarantine response: %v", h)
		}
		if row.detail != "" {
			wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, root+row.detail, nil, nil, http.StatusForbidden)
		}
		status := row.emptyIndexStatus
		if root == groupBase {
			status = http.StatusOK
		}
		if _, index := wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, root+row.index, nil, nil, status); bytes.Contains(index, []byte("1.0.0")) {
			t.Fatalf("quarantined release visible at %s%s: %s", root, row.index, index)
		}
	}
	block(proxy)
	wave4HTTP(t, ctx, server, admin.Token, http.MethodGet, proxyBase+row.binary("1.0.0"), nil, nil, http.StatusForbidden)
}

func wave5Publish(t *testing.T, ctx context.Context, server *httptest.Server, token, base string, row wave5Format, payload []byte) {
	t.Helper()
	switch row.format {
	case "swift", "ansible":
		var multipartBody bytes.Buffer
		writer := multipart.NewWriter(&multipartBody)
		field, method, path, status := "source-archive", http.MethodPut, row.upload("1.0.0"), http.StatusCreated
		if row.format == "ansible" {
			field, method, path, status = "file", http.MethodPost, "api/v3/artifacts/collections/", http.StatusAccepted
		} else {
			mustV10(t, writer.WriteField("metadata", `{"repositoryURL":"https://example.invalid/demo"}`))
		}
		part, err := writer.CreateFormFile(field, "artifact")
		mustV10(t, err)
		_, err = part.Write(payload)
		mustV10(t, err)
		mustV10(t, writer.Close())
		h, _ := wave4HTTP(t, ctx, server, token, method, base+path, multipartBody.Bytes(), http.Header{"Content-Type": {writer.FormDataContentType()}}, status)
		if row.format == "ansible" {
			wave4HTTP(t, ctx, server, token, http.MethodGet, strings.TrimPrefix(h.Get("Location"), server.URL), nil, nil, http.StatusOK)
		} else if _, ids := wave4HTTP(t, ctx, server, token, http.MethodGet, base+"identifiers?url=https%3A%2F%2Fexample.invalid%2Fdemo", nil, nil, http.StatusOK); !bytes.Contains(ids, []byte("org.demo")) {
			t.Fatalf("identifiers: %s", ids)
		}
	case "hex":
		wave4HTTP(t, ctx, server, token, http.MethodPost, base+"api/publish", payload, nil, http.StatusCreated)
		wave4HTTP(t, ctx, server, token, http.MethodGet, base+"versions", nil, nil, http.StatusOK)
	case "cran":
		wave4HTTP(t, ctx, server, token, http.MethodGet, base+"src/contrib/PACKAGES.gz", nil, nil, http.StatusOK)
	case "cocoapods":
		wave4HTTP(t, ctx, server, token, http.MethodGet, base+"CocoaPods-version.yml", nil, nil, http.StatusOK)
	}
}
