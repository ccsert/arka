package e2e

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/cargo"
	"github.com/ccsert/arka/internal/formats/composer"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/huggingface"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/nuget"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/formats/rubygems"
	"github.com/ccsert/arka/pkg/api"
)

type sourceMigrationAsset struct {
	path, mediaType string
	data            []byte
	generated       bool
	checksum        string
}

type migrationProtocolCheck struct {
	path, mediaType string
	exact           []byte
	contains        []string
}

type migrationFormatCase struct {
	format, rawFormat string
	assets            []sourceMigrationAsset
	checks            []migrationProtocolCheck
}

func TestLivePostgresNexusMigrationFifteenFormats(t *testing.T) {
	f := newV10Fixture(t, "arka-e2e-migration-formats",
		raw.New(), maven.New(), npm.New(), pypi.New(), oci.New(), golang.New(), cargo.New(), helm.New(),
		conan.New(), nuget.New(), apt.New(), rpm.New(), composer.New(), rubygems.New(), huggingface.New())
	matrix := nexusMigrationFormatCases(t)
	cli := f.server(t)
	nexus, downloads := serveNexusMigrationMatrix(t, matrix)
	ctx := f.ctx
	source, err := cli.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{
		Name: "nexus-fidelity", Driver: "nexus3", BaseURL: nexus.URL,
	})
	mustV10(t, err)
	const prefix = "from-nexus-"
	const supportedRepos = 17
	t.Run("preflight_and_topology", func(t *testing.T) {
		report, err := cli.PreflightMigrationSource(ctx, source.ID)
		mustV10(t, err)
		if !report.Reachable || !report.RepositoriesReadable || !report.RepositorySettingsReadable ||
			report.SecurityAPIReadable || report.Version != "3.87.0-01" || report.Server != "Nexus/3.87.0-01" ||
			report.HostedCount != 16 || report.ProxyCount != 1 || report.GroupCount != 1 ||
			report.SupportedCount != supportedRepos || report.UnsupportedCount != 1 ||
			len(report.Warnings) != 1 || !strings.Contains(report.Warnings[0], "roles returned HTTP 403") {
			t.Fatalf("unexpected preflight report: %+v", report)
		}
		input := api.ProvisionFromSourceRequest{Mode: "preserve_topology", NamePrefix: prefix, AnonymousRead: true, DryRun: true}
		plan, err := cli.ProvisionFromMigrationSource(ctx, source.ID, input)
		mustV10(t, err)
		if plan.Planned != supportedRepos || plan.Created != 0 || plan.Unsupported != 1 || plan.Failed != 0 {
			t.Fatalf("unexpected dry-run: %+v", plan)
		}
		input.DryRun = false
		provisioned, err := cli.ProvisionFromMigrationSource(ctx, source.ID, input)
		mustV10(t, err)
		if provisioned.Created != supportedRepos || provisioned.Unsupported != 1 || provisioned.Failed != 0 {
			t.Fatalf("unexpected provisioning: %+v", provisioned)
		}
		hosted, err := f.store.GetRepositoryByName(ctx, prefix+"raw")
		mustV10(t, err)
		proxy, err := f.store.GetRepositoryByName(ctx, prefix+"raw-proxy")
		mustV10(t, err)
		group, err := f.store.GetRepositoryByName(ctx, prefix+"raw-group")
		mustV10(t, err)
		if hosted.Type != domain.RepoTypeHosted || proxy.Type != domain.RepoTypeProxy ||
			proxy.Upstream == nil || proxy.Upstream.URL != "https://packages.example.test/raw/" ||
			group.Type != domain.RepoTypeGroup || !slices.Equal(group.MemberIDs, []domain.RepoID{proxy.ID, hosted.ID}) {
			t.Fatalf("unexpected topology: hosted=%+v proxy=%+v group=%+v", hosted, proxy, group)
		}
		repeat, err := cli.ProvisionFromMigrationSource(ctx, source.ID, input)
		mustV10(t, err)
		if repeat.Skipped != supportedRepos || repeat.Created != 0 || repeat.Failed != 0 {
			t.Fatalf("unexpected repeated provisioning: %+v", repeat)
		}
	})
	for _, fixture := range matrix {
		t.Run(fixture.format, func(t *testing.T) {
			repo, err := f.store.GetRepositoryByName(ctx, prefix+fixture.format)
			mustV10(t, err)
			request := api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: fixture.format, TargetRepoID: repo.ID.String()}
			run := func() api.MigrationJob {
				job, err := cli.StartMigrationJob(ctx, request)
				mustV10(t, err)
				return waitForMigrationJob(t, ctx, cli, job.ID)
			}
			var generated int64
			for _, asset := range fixture.assets {
				if asset.generated {
					generated++
				}
			}
			wantRemote := int64(len(fixture.assets)) - generated
			before := downloads.Load()
			first := run()
			if first.Status != "completed" || first.ImportedCount <= 0 || first.FailedCount != 0 ||
				first.ImportedCount+first.SkippedCount != int64(len(fixture.assets)) || first.SkippedCount < generated ||
				downloads.Load()-before != first.ImportedCount {
				t.Fatalf("first migration: %+v, downloads=%d", first, downloads.Load()-before)
			}
			before = downloads.Load()
			second := run()
			if second.Status != "completed" || second.ImportedCount != 0 || second.FailedCount != 0 ||
				second.SkippedCount != int64(len(fixture.assets)) || downloads.Load() != before {
				t.Fatalf("rerun was not idempotent: %+v, downloads=%d", second, downloads.Load()-before)
			}

			strict := false
			result, err := cli.VerifyMigrationParity(ctx, source.ID, api.VerifyMigrationRequest{
				SourceRepoName: fixture.format, TargetRepoID: repo.ID.String(), AllowExtraInArka: &strict, ShadowReadSample: 5,
			})
			mustV10(t, err)
			if !result.ReadyForCutover || result.TotalRemote != wantRemote || result.Matched != wantRemote ||
				result.SkippedGeneratedCount != generated || result.MissingCount != 0 || result.ChecksumMismatchCount != 0 ||
				result.ExtraInArkaCount != 0 || result.ShadowReadFailed != 0 || int64(result.ShadowReadChecked) != min(5, wantRemote) ||
				downloads.Load()-before != int64(result.ShadowReadChecked) {
				t.Fatalf("strict parity: %+v", result)
			}
			for _, check := range fixture.checks {
				path := "/repository/" + repo.Name + "/" + check.path
				if strings.HasPrefix(check.path, "/v2/") {
					path = "/v2/" + repo.Name + "/" + strings.TrimPrefix(check.path, "/v2/")
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, cli.BaseURL+path, nil)
				mustV10(t, err)
				req.Header.Set("Authorization", "Bearer "+cli.Token)
				resp, err := http.DefaultClient.Do(req)
				mustV10(t, err)
				body, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				mustV10(t, err)
				if resp.StatusCode != http.StatusOK || (check.exact != nil && !bytes.Equal(body, check.exact)) {
					t.Errorf("GET %s returned HTTP %d with unexpected payload %q", path, resp.StatusCode, body)
					continue
				}
				if check.mediaType != "" && !strings.HasPrefix(resp.Header.Get("Content-Type"), check.mediaType) {
					t.Errorf("GET %s content-type %q, want %s", path, resp.Header.Get("Content-Type"), check.mediaType)
				}
				if strings.HasSuffix(check.mediaType, "json") && !json.Valid(body) {
					t.Errorf("GET %s returned invalid JSON: %q", path, body)
				}
				for _, token := range check.contains {
					if !bytes.Contains(body, []byte(token)) {
						t.Errorf("GET %s missing %q in %q", path, token, body)
					}
				}
			}
			t.Logf("imported=%d rerun-skipped=%d generated=%d shadow=%d/%d native=%d",
				first.ImportedCount, second.SkippedCount, generated, result.ShadowReadPassed, result.ShadowReadChecked, len(fixture.checks))
		})
	}
}

func serveNexusMigrationMatrix(t *testing.T, matrix []migrationFormatCase) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	type topology struct {
		Proxy *struct {
			RemoteURL string `json:"remoteUrl"`
		} `json:"proxy,omitempty"`
		Group *struct {
			MemberNames []string `json:"memberNames"`
		} `json:"group,omitempty"`
	}
	type repository struct {
		Name       string   `json:"name"`
		Format     string   `json:"format"`
		Type       string   `json:"type"`
		URL        string   `json:"url"`
		Online     bool     `json:"online"`
		Attributes topology `json:"attributes"`
	}
	type inventoryAsset struct {
		Path        string            `json:"path"`
		DownloadURL string            `json:"downloadUrl"`
		ContentType string            `json:"contentType"`
		FileSize    int               `json:"fileSize"`
		Checksum    map[string]string `json:"checksum"`
	}
	assetsByRepo := make(map[string][]sourceMigrationAsset, len(matrix))
	var downloads atomic.Int64
	for _, row := range matrix {
		assetsByRepo[row.format] = row.assets
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const apiRoot = "/service/rest/v1/"
		w.Header().Set("Server", "Nexus/3.87.0-01")
		switch r.URL.Path {
		case apiRoot + "status":
			w.WriteHeader(http.StatusOK)
		case apiRoot + "security/roles":
			http.Error(w, "role listing requires an elevated privilege", http.StatusForbidden)
		case apiRoot + "repositories", apiRoot + "repositorySettings":
			base := "http://" + r.Host + "/repository/"
			// Deliberately return the group before its members.
			repositories := []repository{
				{Name: "raw-group", Format: "raw", Type: "group", URL: base + "raw-group", Online: true},
				{Name: "raw-proxy", Format: "raw", Type: "proxy", URL: base + "raw-proxy", Online: true},
				{Name: "unsupported", Format: "unknown", Type: "hosted", URL: base + "unsupported", Online: true},
			}
			for _, row := range matrix {
				repositories = append(repositories, repository{Name: row.format, Format: row.rawFormat, Type: "hosted", URL: base + row.format, Online: true})
			}
			if strings.HasSuffix(r.URL.Path, "repositorySettings") {
				repositories[0].Attributes.Group = &struct {
					MemberNames []string `json:"memberNames"`
				}{[]string{"raw-proxy", "raw"}}
				repositories[1].Attributes.Proxy = &struct {
					RemoteURL string `json:"remoteUrl"`
				}{"https://packages.example.test/raw/"}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(repositories)
		case apiRoot + "assets":
			repo := r.URL.Query().Get("repository")
			rows, ok := assetsByRepo[repo]
			if !ok {
				http.NotFound(w, r)
				return
			}
			var page struct {
				Items             []inventoryAsset `json:"items"`
				ContinuationToken *string          `json:"continuationToken"`
			}
			mid := max(1, len(rows)/2)
			switch r.URL.Query().Get("continuationToken") {
			case "":
				if mid < len(rows) {
					token := "next page"
					page.ContinuationToken = &token
					rows = rows[:mid]
				}
			case "next page":
				rows = rows[mid:]
			default:
				http.Error(w, "invalid continuation token", http.StatusBadRequest)
				return
			}
			page.Items = make([]inventoryAsset, 0, len(rows))
			for _, asset := range rows {
				sums := map[string]string{"sha256": sha256Hex(asset.data), "sha1": sha1Hex(asset.data), "md5": fmt.Sprintf("%x", md5.Sum(asset.data))}
				switch asset.checksum {
				case "sha1":
					delete(sums, "sha256")
				case "md5":
					delete(sums, "sha256")
					delete(sums, "sha1")
				}
				page.Items = append(page.Items, inventoryAsset{
					Path: asset.path, DownloadURL: "http://" + r.Host + "/repository/" + repo + "/" + asset.path,
					ContentType: asset.mediaType, FileSize: len(asset.data), Checksum: sums,
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(page)
		default:
			repo, path, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/repository/"), "/")
			if ok {
				for _, asset := range assetsByRepo[repo] {
					if asset.path == path {
						downloads.Add(1)
						w.Header().Set("Content-Type", asset.mediaType)
						_, _ = w.Write(asset.data)
						return
					}
				}
			}
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &downloads
}

func nexusMigrationFormatCases(t *testing.T) []migrationFormatCase {
	t.Helper()
	file := func(path, mediaType string, content []byte) sourceMigrationAsset {
		return sourceMigrationAsset{path: path, mediaType: mediaType, data: content}
	}
	generated := func(path, mediaType, content string) sourceMigrationAsset {
		return sourceMigrationAsset{path: path, mediaType: mediaType, data: []byte(content), generated: true}
	}
	fallback := func(asset sourceMigrationAsset, algorithm string) sourceMigrationAsset {
		asset.checksum = algorithm
		return asset
	}
	exact := func(path string, expected []byte) migrationProtocolCheck {
		return migrationProtocolCheck{path: path, exact: expected}
	}
	has := func(path, mediaType string, tokens ...string) migrationProtocolCheck {
		return migrationProtocolCheck{path: path, mediaType: mediaType, contains: tokens}
	}

	rawBytes := []byte{0, 1, 2, 3, 255}
	jar := buildZipFixture(t, "META-INF/MANIFEST.MF", "Manifest-Version: 1.0\n")
	pom := []byte(`<project><modelVersion>4.0.0</modelVersion><groupId>com.acme</groupId><artifactId>demo</artifactId><version>1.0</version></project>`)
	mavenIndex := []byte(`<metadata><groupId>com.acme</groupId><artifactId>demo</artifactId><versioning><release>1.0</release><versions><version>1.0</version></versions></versioning></metadata>`)
	npmTarball := migrationTarGzip(t, "package/package.json", `{"name":"@acme/track-b","version":"1.0.0"}`)
	npmPackument := []byte(`{"name":"@acme/track-b","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"@acme/track-b","version":"1.0.0","dist":{"tarball":"https://nexus.example.test/repository/npm/@acme/track-b/-/track-b-1.0.0.tgz"}}}}`)
	pythonPath := "packages/track_b/1.0.0/track_b-1.0.0.tar.gz"
	python := migrationTarGzip(t, "track_b-1.0.0/PKG-INFO", "Metadata-Version: 2.1\nName: track-b\nVersion: 1.0.0\n")

	const dockerManifestType = "application/vnd.docker.distribution.manifest.v2+json"
	const ociManifestType = "application/vnd.oci.image.manifest.v1+json"
	blob := []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`)
	blobPath := "v2/acme/demo/blobs/sha256:" + sha256Hex(blob)
	manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":%q,"config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":%d,"digest":"sha256:%s"},"layers":[]}`, dockerManifestType, len(blob), sha256Hex(blob)))
	manifestPath := "v2/acme/demo/manifests/sha256:" + sha256Hex(manifest)
	tagOnly := []byte(fmt.Sprintf(`{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json","size":%d,"digest":"sha256:%s"},"layers":[]}`, len(blob), sha256Hex(blob)))
	tagOnlyDigest := "v2/acme/demo/manifests/sha256:" + sha256Hex(tagOnly)
	const ociIndexType = "application/vnd.oci.image.index.v1+json"
	const attestationType = "application/vnd.example.attestation+json"
	manifestDigest := sha256Hex(manifest)
	attestation := func(kind string) []byte {
		return fmt.Appendf(nil, `{"schemaVersion":2,"mediaType":%q,"artifactType":%q,"subject":{"mediaType":%q,"digest":"sha256:%s","size":%d},"annotations":{"migration":%q}}`,
			ociManifestType, attestationType, dockerManifestType, manifestDigest, len(manifest), kind)
	}
	tagAttachment, digestAttachment := attestation("tag"), attestation("digest")

	goInfo := []byte(`{"Version":"v1.0.0","Time":"2026-11-24T00:00:00Z"}`)
	goMod := []byte("module example.com/demo\n\ngo 1.23\n")
	goZip := buildZipFixture(t, "example.com/demo@v1.0.0/go.mod", string(goMod))
	crate := migrationTarGzip(t, "demo-crate-1.0.0/Cargo.toml", "[package]\nname = \"demo-crate\"\nversion = \"1.0.0\"\n")
	sparse := []byte(fmt.Sprintf("{\"name\":\"demo-crate\",\"vers\":\"1.0.0\",\"deps\":[],\"cksum\":%q,\"features\":{},\"yanked\":false}\n", sha256Hex(crate)))
	chart := buildChartTGZ(t, "webapp", "1.2.0")
	conanFile := []byte("from conan import ConanFile\n\nclass Demo(ConanFile):\n    name = \"demo\"\n    version = \"1.0\"\n")
	conanPath := "v2/conans/demo/1.0/_/_/revisions/rrev1/files/conanfile.py"
	nuget := buildNupkgFixture(t, "Arka.SDK", "2.1.0")
	// Exercise both a synthesized nuspec and one listed explicitly with bytes distinct from the embedded copy.
	nuspec := []byte(`<package><metadata><id>Arka.SDK</id><version>2.1.0</version><authors>Arka</authors><description>Nexus standalone nuspec</description></metadata></package>`)
	nugetPair := buildNupkgFixture(t, "Arka.Pair", "1.0.0")
	deb := buildDebFixture(t, "arka-cli", "1.4.0-1", "amd64")
	const rpmFilename = "arka-migration-agent-1.0.0-1.noarch.rpm"
	rpmBytes, err := os.ReadFile("testdata/" + rpmFilename)
	mustV10(t, err)
	archive := buildZipFixture(t, "http-kit-1.2.3/composer.json", `{"name":"acme/http-kit","version":"1.2.3","require":{"php":">=8.0"}}`)
	gem := buildGemFixture(t, "arka-kit", "0.9.1")
	hfConfig := []byte(`{"architectures":["LlamaForCausalLM"],"model_type":"llama"}`)

	return []migrationFormatCase{
		{"raw", "raw",
			[]sourceMigrationAsset{fallback(file("release/tool.bin", "application/octet-stream", rawBytes), "md5")},
			[]migrationProtocolCheck{exact("release/tool.bin", rawBytes)}},
		{"maven", "maven2",
			[]sourceMigrationAsset{
				file("com/acme/demo/1.0/demo-1.0.jar", "application/java-archive", jar),
				file("com/acme/demo/1.0/demo-1.0.pom", "application/xml", pom),
				file("com/acme/demo/1.0/demo-1.0.jar.sha1", "text/plain", []byte(sha1Hex(jar))),
				file("com/acme/demo/maven-metadata.xml", "application/xml", mavenIndex),
			},
			[]migrationProtocolCheck{exact("com/acme/demo/1.0/demo-1.0.jar", jar), exact("com/acme/demo/1.0/demo-1.0.pom", pom),
				exact("com/acme/demo/1.0/demo-1.0.jar.sha1", []byte(sha1Hex(jar))),
				has("com/acme/demo/maven-metadata.xml", "", "<version>1.0</version>")}},
		{"npm", "npm",
			[]sourceMigrationAsset{file("@acme/track-b", "application/json", npmPackument), file("@acme/track-b/-/track-b-1.0.0.tgz", "application/gzip", npmTarball)},
			[]migrationProtocolCheck{has("@acme/track-b", "application/json", `"latest":"1.0.0"`, "/repository/from-nexus-npm/@acme/track-b/-/track-b-1.0.0.tgz"), exact("@acme/track-b/-/track-b-1.0.0.tgz", npmTarball)}},
		{"pypi", "pypi",
			[]sourceMigrationAsset{generated("simple/track-b/index.html", "text/html", `<!DOCTYPE html><a href="../../`+pythonPath+`">track_b-1.0.0.tar.gz</a>`),
				file(pythonPath, "application/gzip", python)},
			[]migrationProtocolCheck{has("simple/track-b/", "text/html", "track_b-1.0.0.tar.gz", "#sha256="+sha256Hex(python)),
				exact("packages/track-b/1.0.0/track_b-1.0.0.tar.gz", python)}},
		{"oci", "docker",
			[]sourceMigrationAsset{
				file(blobPath, "application/octet-stream", blob),
				file("v2/acme/demo/manifests/latest", "application/json", manifest),
				file(manifestPath, dockerManifestType, manifest),
				fallback(file("v2/acme/demo/manifests/tag-only", ociManifestType, tagOnly), "sha1"),
				file("v2/acme/demo/manifests/attachment", ociManifestType, tagAttachment),
				file("v2/acme/demo/manifests/sha256:"+sha256Hex(digestAttachment), ociManifestType, digestAttachment),
				generated("v2/acme/demo/_referrers/sha256:"+manifestDigest+"/sha256:"+sha256Hex(tagAttachment)+".json",
					"application/json", `{"obsolete":"source metadata is regenerated"}`),
				generated("v2/acme/demo/tags/list", "application/json", `{"name":"acme/demo","tags":["latest","tag-only"]}`),
			},
			[]migrationProtocolCheck{
				exact("/"+blobPath, blob),
				{path: "/v2/acme/demo/manifests/latest", mediaType: dockerManifestType, exact: manifest},
				{path: "/" + manifestPath, mediaType: dockerManifestType, exact: manifest},
				{path: "/" + tagOnlyDigest, mediaType: ociManifestType, exact: tagOnly},
				has("/v2/acme/demo/referrers/sha256:"+manifestDigest, ociIndexType,
					"sha256:"+sha256Hex(tagAttachment), "sha256:"+sha256Hex(digestAttachment), attestationType),
				has("/v2/acme/demo/tags/list", "application/json", `"name":"acme/demo"`, `"latest"`, `"tag-only"`),
			}},
		{"go", "go",
			[]sourceMigrationAsset{file("example.com/demo/@v/v1.0.0.info", "application/json", goInfo),
				file("example.com/demo/@v/v1.0.0.mod", "text/plain", goMod), file("example.com/demo/@v/v1.0.0.zip", "application/zip", goZip)},
			[]migrationProtocolCheck{exact("example.com/demo/@v/v1.0.0.info", goInfo), exact("example.com/demo/@v/v1.0.0.mod", goMod),
				exact("example.com/demo/@v/v1.0.0.zip", goZip), has("example.com/demo/@v/list", "", "v1.0.0")}},
		{"cargo", "cargo",
			[]sourceMigrationAsset{generated("config.json", "application/json", `{"dl":"https://nexus.example.test/api/v1/crates/{crate}/{version}/download"}`),
				file("de/mo/demo-crate", "text/plain", sparse), file("api/v1/crates/demo-crate/1.0.0/download", "application/gzip", crate)},
			[]migrationProtocolCheck{exact("de/mo/demo-crate", sparse), exact("api/v1/crates/demo-crate/1.0.0/download", crate)}},
		{"helm", "helm",
			[]sourceMigrationAsset{generated("index.yaml", "application/yaml", "apiVersion: v1\nentries:\n  webapp:\n  - version: 1.2.0\n    urls: [webapp-1.2.0.tgz]\n"),
				file("webapp-1.2.0.tgz", "application/gzip", chart)},
			[]migrationProtocolCheck{has("index.yaml", "", "webapp:", "1.2.0"), exact("charts/webapp-1.2.0.tgz", chart)}},
		{"conan", "conan",
			[]sourceMigrationAsset{file(conanPath, "text/x-python", conanFile)},
			[]migrationProtocolCheck{exact(conanPath, conanFile), has("v2/conans/search?q=demo", "application/json", "demo/1.0")}},
		{"nuget", "nuget",
			[]sourceMigrationAsset{generated("v3/index.json", "application/json", `{"version":"3.0.0","resources":[]}`),
				generated("registration/arka.sdk/index.json", "application/json", `{"count":1,"items":[]}`),
				file("flatcontainer/arka.sdk/2.1.0/arka.sdk.nuspec", "application/xml", nuspec),
				file("flatcontainer/arka.sdk/2.1.0/arka.sdk.2.1.0.nupkg", "application/octet-stream", nuget),
				file("Arka.Pair/1.0.0/Arka.Pair.1.0.0.nupkg", "application/octet-stream", nugetPair)},
			[]migrationProtocolCheck{has("v3/index.json", "application/json", "PackageBaseAddress"),
				has("v3-flatcontainer/arka.sdk/index.json", "application/json", `"2.1.0"`),
				exact("v3-flatcontainer/arka.sdk/2.1.0/arka.sdk.nuspec", nuspec),
				exact("v3-flatcontainer/arka.sdk/2.1.0/arka.sdk.2.1.0.nupkg", nuget),
				has("v3-flatcontainer/arka.pair/1.0.0/arka.pair.nuspec", "application/xml", "<id>Arka.Pair</id>")}},
		{"apt", "apt",
			[]sourceMigrationAsset{generated("dists/stable/Release", "text/plain", "Suite: stable\nComponents: main\nArchitectures: amd64\n"),
				generated("dists/stable/main/binary-amd64/Packages", "text/plain", "Package: arka-cli\nVersion: 1.4.0-1\nFilename: pool/arka-cli_1.4.0-1_amd64.deb\n"),
				fallback(file("pool/arka-cli_1.4.0-1_amd64.deb", "application/vnd.debian.binary-package", deb), "sha1")},
			[]migrationProtocolCheck{has("dists/stable/main/binary-amd64/Packages", "", "Package: arka-cli", "Filename: pool/main/a/arka-cli/"),
				exact("pool/main/a/arka-cli/arka-cli_1.4.0-1_amd64.deb", deb)}},
		{"rpm", "yum",
			[]sourceMigrationAsset{generated("repodata/repomd.xml", "application/xml", `<repomd xmlns="http://linux.duke.edu/metadata/repo"><data type="primary"><location href="repodata/primary.xml.gz"/></data></repomd>`),
				fallback(file("Packages/a/"+rpmFilename, "application/x-rpm", rpmBytes), "md5")},
			[]migrationProtocolCheck{has("repodata/repomd.xml", "", "<repomd", `type="primary"`), exact("packages/noarch/"+rpmFilename, rpmBytes)}},
		{"composer", "composer",
			[]sourceMigrationAsset{generated("packages.json", "application/json", `{"packages":[],"metadata-url":"/p2/%package%.json"}`),
				generated("p2/acme/http-kit.json", "application/json", `{"packages":{"acme/http-kit":[{"version":"1.2.3"}]}}`),
				file("archives/acme/http-kit/1.2.3.zip", "application/zip", archive)},
			[]migrationProtocolCheck{has("p2/acme/http-kit.json", "application/json", "acme/http-kit", "1.2.3"), exact("dists/acme/http-kit/1.2.3.zip", archive)}},
		{"rubygems", "rubygems",
			[]sourceMigrationAsset{generated("versions", "text/plain", "---\narka-kit 0.9.1\n"),
				{path: "specs.4.8.gz", mediaType: "application/gzip", data: migrationGzip(t, []byte{'\x04', '\x08', '[', 0}), generated: true},
				file("gems/arka-kit-0.9.1.gem", "application/octet-stream", gem)},
			[]migrationProtocolCheck{has("versions", "", "arka-kit 0.9.1"), exact("gems/arka-kit-0.9.1.gem", gem)}},
		{"huggingface", "huggingface",
			[]sourceMigrationAsset{file("acme/demo-llm/resolve/main/config.json", "application/json", hfConfig)},
			[]migrationProtocolCheck{exact("acme/demo-llm/resolve/main/config.json", hfConfig), has("api/models/acme/demo-llm", "application/json", "acme/demo-llm")}},
	}
}

func migrationTarGzip(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	mustV10(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}))
	_, err := io.WriteString(tw, content)
	mustV10(t, err)
	mustV10(t, tw.Close())
	return migrationGzip(t, buf.Bytes())
}

func migrationGzip(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, err := gz.Write(raw)
	mustV10(t, err)
	mustV10(t, gz.Close())
	return buf.Bytes()
}
