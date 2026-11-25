package composer

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func testZIP(t *testing.T, path, raw string) []byte {
	t.Helper()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	file, err := z.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestHostedComposerProtocol(t *testing.T) {
	rt, repo := newRuntime(), testRepo("php", domain.RepoTypeHosted)
	zip := testZIP(t, "src-v1/composer.json", `{"name":"demo/package","type":"library","description":"demo","license":"MIT","require":{"php":">=8.0"},"autoload":{"psr-4":{"Demo\\":"src/"}}}`)
	path := "dists/demo/package/1.0.0.zip"
	request(t, rt, repo, "PUT", path, bytes.NewReader(zip), false, 403)
	request(t, rt, repo, "PUT", path, bytes.NewReader(zip), true, 201)
	if rt.coordinate.Version != "1.0.0" || !strings.Contains(string(rt.coordinate.Attributes), "autoload") {
		t.Fatalf("coordinate %+v", rt.coordinate)
	}
	root := request(t, rt, repo, "GET", "packages.json", nil, false, 200)
	if !strings.Contains(root.Body.String(), "/repository/php/p2/%package%.json") {
		t.Fatal(root.Body)
	}
	request(t, rt, repo, "HEAD", "packages.json", nil, false, 304, "If-None-Match", root.Header().Get("ETag"))
	w := request(t, rt, repo, "GET", "p2/demo/package.json", nil, false, 200)
	var metadata packageMetadata
	if err := json.Unmarshal(w.Body.Bytes(), &metadata); err != nil || len(metadata.Packages["demo/package"]) != 1 {
		t.Fatalf("invalid p2 %s, %v", w.Body, err)
	}
	entry := metadata.Packages["demo/package"][0]
	asset := rt.assets[repo.ID][path].asset
	if !strings.Contains(string(entry["dist"]), asset.SHA1) || !strings.Contains(string(entry["dist"]), "https://arka.test/repository/php/"+path) {
		t.Fatal(string(entry["dist"]))
	}
	request(t, rt, repo, "GET", path, nil, false, 206, "Range", "bytes=0-3")
	if !rt.writeOptions.AllowPresignRedirect {
		t.Fatal("presign disabled")
	}
	dev := testZIP(t, "composer.json", `{"name":"demo/package","version":"dev-main"}`)
	var body bytes.Buffer
	multipartWriter := multipart.NewWriter(&body)
	part, err := multipartWriter.CreateFormFile("package", "package.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(dev)
	_ = multipartWriter.Close()
	request(t, rt, repo, "POST", "packages/upload", &body, true, 201, "Content-Type", multipartWriter.FormDataContentType())
	request(t, rt, repo, "GET", "p2/demo/package~dev.json", nil, false, 200)
	result, err := New().ReindexRepository(t.Context(), rt, repo)
	if err != nil || result.MetadataUpdated != 3 || result.ArtifactsIndexed != 2 {
		t.Fatalf("reindex = %+v, %v", result, err)
	}
	request(t, rt, repo, "DELETE", path, nil, true, 204)
	request(t, rt, repo, "GET", "p2/demo/package.json", nil, false, 404)
}

func TestComposerProxyAndGroup(t *testing.T) {
	rt := newRuntime()
	local, proxy, group := testRepo("local", domain.RepoTypeHosted), testRepo("proxy", domain.RepoTypeProxy), testRepo("group", domain.RepoTypeGroup)
	proxy.Upstream = &domain.UpstreamConfig{URL: "https://upstream.test/base"}
	rt.members = []domain.Repository{local, proxy}
	rt.upstream["packages.json"] = []byte(`{}`)
	rt.upstream["p2/demo/pkg.json"] = []byte(`{"packages":{"demo/pkg":[{"name":"demo/pkg","version":"1.0","description":"upstream","dist":{"type":"zip","url":"https://upstream.test/base/file/a.zip"}},{"version":"2.0","description":"__unset","dist":{"type":"zip","url":"/base/file/b.zip"}}]},"minified":"composer/2.0"}`)
	rt.upstream["file/a.zip"] = []byte("upstream-a")
	rt.upstream["file/b.zip"] = []byte("upstream-b")
	zip := testZIP(t, "composer.json", `{"name":"demo/pkg","version":"1.0","description":"local"}`)
	request(t, rt, local, "PUT", "packages/upload/demo/pkg/1.0", bytes.NewReader(zip), true, 201)
	request(t, rt, proxy, "GET", "packages.json", nil, false, 200)
	path := "p2/demo/pkg.json"
	w := request(t, rt, group, "GET", path, nil, false, 200)
	want := []string{`"version":"2.0"`, `"description":"local"`, `"description":"__unset"`, "/repository/group/dists/demo/pkg/2.0.zip"}
	for _, fragment := range want {
		if !strings.Contains(w.Body.String(), fragment) {
			t.Fatalf("missing %s in %s", fragment, w.Body)
		}
	}
	got := request(t, rt, group, "GET", "dists/demo/pkg/1.0.zip", nil, false, 200)
	if !bytes.Equal(got.Body.Bytes(), zip) {
		t.Fatal("group did not select first distribution")
	}
	got = request(t, rt, group, "GET", "dists/demo/pkg/2.0.zip", nil, false, 200)
	if got.Body.String() != "upstream-b" || rt.deref[len(rt.deref)-1].Mutable {
		t.Fatalf("unexpected proxied distribution: %s", got.Body)
	}
	rt.denied[local.ID] = true
	got = request(t, rt, group, "GET", path, nil, false, 200)
	if strings.Contains(got.Body.String(), `"description":"local"`) {
		t.Fatal("group included a denied member")
	}
	rt.denied[group.ID] = true
	request(t, rt, group, "GET", path, nil, false, 403)
}

func TestComposerPathAndImport(t *testing.T) {
	d := New()
	for _, path := range []string{"", "dists/a/../1.zip", "dists/a//1.zip", "dists/a/b/1\\.zip"} {
		if _, _, err := d.ParsePath(path); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	rt, repo := newRuntime(), testRepo("hosted", domain.RepoTypeHosted)
	raw := testZIP(t, "composer.json", `{"name":"demo/ported","version":"1.0.0"}`)
	asset, err := d.ImportAsset(t.Context(), rt, repo, "legacy/port.zip", "application/zip", bytes.NewReader(raw), "")
	if err != nil || asset.Path != "dists/demo/ported/1.0.0.zip" {
		t.Fatalf("import: %s", fmt.Sprint(asset.Path, " ", err))
	}
}

func TestComposerExternalDistributionRedirect(t *testing.T) {
	rt, repo := newRuntime(), testRepo("proxy", domain.RepoTypeProxy)
	repo.Upstream = &domain.UpstreamConfig{URL: "https://packagist.test"}
	rt.upstream["p2/demo/pkg.json"] = []byte(`{"packages":{"demo/pkg":[{"name":"demo/pkg","version":"1.0","dist":{"type":"zip","url":"https://publisher.test/project.zip"}}]}}`)
	w := request(t, rt, repo, "GET", "p2/demo/pkg.json", nil, false, 200)
	if !strings.Contains(w.Body.String(), "https://arka.test/repository/proxy/dists/demo/pkg/1.0.zip") {
		t.Fatal(w.Body)
	}
	w = request(t, rt, repo, "GET", "dists/demo/pkg/1.0.zip", nil, false, 302)
	if w.Header().Get("Location") != "https://publisher.test/project.zip" {
		t.Fatal(w.Header())
	}
}
