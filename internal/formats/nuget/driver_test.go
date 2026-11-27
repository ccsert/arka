package nuget

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func nuspec(id, version string) string {
	return fmt.Sprintf(`<?xml version="1.0"?><package xmlns="http://schemas.microsoft.com/packaging/2013/05/nuspec.xsd"><metadata>
		<id>%s</id><version>%s</version><authors>Ada, Lin</authors><description>Demo package</description>
		<tags>unit nuance</tags><projectUrl>https://example.org</projectUrl><license type="expression">MIT</license>
		<dependencies><group targetFramework="net8.0"><dependency id="Example.Core" version="[1.0.0,2.0.0)" /></group></dependencies>
		</metadata></package>`, id, version)
}

func nupkg(t *testing.T, id, version string) []byte {
	t.Helper()
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	f, err := archive.Create(id + ".nuspec")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(nuspec(id, version))); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func decode[T any](t *testing.T, body []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNuGetHostedLifecycle(t *testing.T) {
	d, rt := New(), newRuntime()
	host := repository("host", domain.RepoTypeHosted)
	raw := nupkg(t, "Arka.Demo", "01.2.0.0+build")
	request(t, d, rt, host, http.MethodPut, publishPath, raw, nil, 201)
	var form bytes.Buffer
	multi := multipart.NewWriter(&form)
	part, err := multi.CreateFormFile("package", "demo.nupkg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(nupkg(t, "Arka.Demo", "1.10.0-RC.2")); err != nil {
		t.Fatal(err)
	}
	if err := multi.Close(); err != nil {
		t.Fatal(err)
	}
	request(t, d, rt, host, http.MethodPut, publishPath+"/", form.Bytes(), http.Header{"Content-Type": {multi.FormDataContentType()}}, 201)
	request(t, d, rt, host, http.MethodPut, publishPath+"%2F", raw, nil, http.StatusBadRequest)

	for _, p := range []string{"index.json", "v3/index.json"} {
		index := decode[serviceIndex](t, request(t, d, rt, host, "GET", p, nil, nil, 200).Body.Bytes())
		if index.Version != "3.0.0" || len(index.Resources) != 6 || index.Resources[5].ID != "https://arka.example/repository/host/api/v2/package" {
			t.Fatalf("service index %+v", index)
		}
	}
	versionsPath := "v3-flatcontainer/arka.demo/index.json"
	versions := decode[versionIndex](t, request(t, d, rt, host, "GET", versionsPath, nil, nil, 200).Body.Bytes())
	if !reflect.DeepEqual(versions.Versions, []string{"1.2.0", "1.10.0-rc.2"}) {
		t.Fatalf("versions %+v", versions)
	}
	path := flatPackagePath("arka.demo", "1.2.0")
	full := request(t, d, rt, host, "GET", path, nil, nil, 200)
	if !bytes.Equal(full.Body.Bytes(), raw) || full.Header().Get("ETag") == "" {
		t.Fatal("download or ETag mismatch")
	}
	request(t, d, rt, host, "GET", path, nil, http.Header{"If-None-Match": {full.Header().Get("ETag")}}, 304)
	partial := request(t, d, rt, host, "GET", path, nil, http.Header{"Range": {"bytes=0-3"}}, 206)
	if !bytes.Equal(partial.Body.Bytes(), raw[:4]) || partial.Header().Get("Content-Range") == "" {
		t.Fatal("range mismatch")
	}
	request(t, d, presigningRuntime{rt}, host, "GET", path, nil, nil, 302)
	nuspecPath := flatNuspecPath("arka.demo", "1.2.0")
	request(t, d, presigningRuntime{rt}, host, "GET", nuspecPath, nil, nil, 200)

	reg := decode[registrationIndex](t, request(t, d, rt, host, "GET", "v3-registration/arka.demo/index.json", nil, nil, 200).Body.Bytes())
	catalog := reg.Items[0].Items[0].Catalog
	if !catalog.Listed || catalog.ID != "Arka.Demo" || catalog.Authors != "Ada, Lin" || catalog.License != "MIT" ||
		len(catalog.Groups) != 1 || catalog.Groups[0].Dependencies[0].ID != "Example.Core" ||
		!strings.HasSuffix(catalog.PackageContent, path) {
		t.Fatalf("catalog %+v", catalog)
	}
	request(t, d, rt, host, "GET", "v3-registration/arka.demo/1.2.0.json", nil, nil, 200)
	request(t, d, rt, host, "GET", strings.TrimPrefix(catalog.URL, "https://arka.example/repository/host/"), nil, nil, 200)
	search := decode[searchResult](t, request(t, d, rt, host, "GET", "v3/search?q=nuance&skip=0&take=1&prerelease=true", nil, nil, 200).Body.Bytes())
	if search.TotalHits != 1 || len(search.Data) != 1 || search.Data[0].Version != "1.10.0-rc.2" {
		t.Fatalf("search %+v", search)
	}
	result, err := d.ReindexRepository(context.Background(), rt, host)
	if err != nil || result.ArtifactsIndexed != 2 || result.MetadataUpdated != 1 {
		t.Fatalf("reindex %+v: %v", result, err)
	}
	if _, err := rt.HeadAsset(context.Background(), host, versionsPath); err != nil {
		t.Fatal(err)
	}

	request(t, d, rt, host, "DELETE", publishPath+"/Arka.Demo/1.2", nil, nil, 204)
	request(t, d, rt, host, "GET", path, nil, nil, 404)
	request(t, d, rt, host, "GET", nuspecPath, nil, nil, 404)
	request(t, d, rt, host, "DELETE", publishPath+"/Arka.Demo/1.10.0-RC.2", nil, nil, 204)
	request(t, d, rt, host, "GET", versionsPath, nil, nil, 404)
	if _, err := d.ReindexRepository(context.Background(), rt, host); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.HeadAsset(context.Background(), host, versionsPath); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatal("stale index was not removed")
	}

	rt.block = domain.PermWrite
	request(t, d, rt, host, "PUT", publishPath, raw, nil, 403)
	request(t, d, rt, host, "PUT", publishPath+"/", raw, nil, 403)
	request(t, d, rt, host, "DELETE", publishPath+"/Arka.Demo/1.2", nil, nil, 403)
	rt.block = domain.PermRead
	request(t, d, rt, host, "HEAD", "v3/index.json", nil, nil, 403)
}

func TestNuGetProxyDiscoveryCacheAndGroup(t *testing.T) {
	d, rt := New(), newRuntime()
	proxy := repository("proxy", domain.RepoTypeProxy)
	proxy.Upstream = &domain.UpstreamConfig{URL: "https://up.example/v3/index.json"}
	host := repository("host", domain.RepoTypeHosted)
	denied := repository("private", domain.RepoTypeHosted)
	group := repository("group", domain.RepoTypeGroup)
	rt.members = []domain.Repository{host, proxy, denied}
	rt.upstream["v3/index.json"] = []byte(`{"version":"3.0.0","resources":[
		{"@id":"https://up.example/flat/","@type":"PackageBaseAddress/3.0.0"},
		{"@id":"https://up.example/reg/","@type":"RegistrationsBaseUrl/3.6.0"},
		{"@id":"https://up.example/query","@type":"SearchQueryService/3.5.0"}]}`)
	rt.upstream["flat/arka.demo/index.json"] = []byte(`{"versions":["1.0.0","2.0.0"]}`)
	rt.upstream["flat/arka.demo/2.0.0/arka.demo.2.0.0.nupkg"] = nupkg(t, "Arka.Demo", "2.0.0")
	rt.upstream["flat/arka.demo/2.0.0/arka.demo.nuspec"] = []byte(nuspec("Arka.Demo", "2.0.0"))
	rt.upstream["reg/arka.demo/index.json"] = []byte(`{"items":[{"@id":"https://up.example/reg/arka.demo/page.json","count":1}]}`)
	rt.upstream["reg/arka.demo/page.json"] = []byte(`{"items":[{"catalogEntry":{"id":"Arka.Demo","version":"1.0.0","authors":["Upstream"],"tags":"optional tag"}}]}`)
	rt.upstream["query?prerelease=false&q=arka&semVerLevel=2.0.0&skip=0&take=1"] = []byte(`{"totalHits":42,"data":[{"id":"Arka.Demo","version":"2.0.0"}]}`)
	request(t, d, rt, host, "POST", publishPath, nupkg(t, "Arka.Demo", "1.0.0"), nil, 201)
	request(t, d, rt, denied, "PUT", "", nupkg(t, "Arka.Demo", "3.0.0"), nil, 201)
	rt.denied[denied.ID] = true

	p := flatPackagePath("arka.demo", "2.0.0")
	request(t, d, rt, proxy, "GET", p, nil, nil, 200)
	request(t, d, rt, group, "GET", p, nil, nil, 200)
	if rt.fetched["flat/arka.demo/2.0.0/arka.demo.2.0.0.nupkg"] != 1 {
		t.Fatalf("expected proxy cache hit: %v", rt.fetched)
	}
	v := decode[versionIndex](t, request(t, d, rt, group, "GET", "v3-flatcontainer/arka.demo/index.json", nil, nil, 200).Body.Bytes())
	if !reflect.DeepEqual(v.Versions, []string{"1.0.0", "2.0.0"}) {
		t.Fatalf("merged versions %+v", v)
	}
	g := decode[registrationIndex](t, request(t, d, rt, group, "GET", "v3-registration/arka.demo/index.json", nil, nil, 200).Body.Bytes())
	if item := g.Items[0].Items[0].Catalog; item.Authors != "Ada, Lin" || !strings.Contains(item.PackageContent, "/group/") {
		t.Fatalf("merged registration %+v", g)
	}
	preg := decode[registrationIndex](t, request(t, d, rt, proxy, "GET", "v3-registration/arka.demo/index.json", nil, nil, 200).Body.Bytes())
	if item := preg.Items[0].Items[0].Catalog; item.Authors != "Upstream" || !item.Listed || item.URL == "" {
		t.Fatalf("discovered registration page %+v", preg)
	}
	res := decode[searchResult](t, request(t, d, rt, proxy, "GET", "v3/search?q=arka&take=1", nil, nil, 200).Body.Bytes())
	if res.TotalHits != 42 || !strings.Contains(res.Data[0].URL, "/proxy/") {
		t.Fatalf("proxied search %+v", res)
	}
	request(t, d, rt, proxy, "PUT", publishPath, nupkg(t, "New", "1.0"), nil, 405)
}

func TestNuGetImportAndValidation(t *testing.T) {
	d, rt := New(), newRuntime()
	host := repository("host", domain.RepoTypeHosted)
	for _, p := range []string{"../x", "a//b", `a\b`, "/x", "a/", publishPath + "//", publishPath + "/../", publishPath + "%2f", "api//v2/package/"} {
		if _, _, err := d.ParsePath(p); err == nil {
			t.Fatalf("accepted unsafe path %q", p)
		}
	}
	p, c, err := d.ParsePath("nexus/Arka.Demo.1.2.3.nupkg")
	if err != nil || p != flatPackagePath("arka.demo", "1.2.3") || c.Name != "arka.demo" {
		t.Fatalf("import path %q %+v %v", p, c, err)
	}
	raw := nupkg(t, "Arka.Demo", "1.2.3")
	ctx := context.Background()
	if _, err := d.ImportAsset(ctx, rt, host, "legacy.nupkg", "", bytes.NewReader(raw), "bogus"); !domain.IsCode(err, domain.ErrCodeChecksumMismatch) {
		t.Fatal(err)
	}
	if len(rt.assets[host.ID]) != 0 {
		t.Fatal("checksum failure wrote an asset")
	}
	a, err := d.ImportAsset(ctx, rt, host, "legacy.nupkg", "", bytes.NewReader(raw), "")
	if err != nil || a.Path != p || len(rt.assets[host.ID]) != 2 {
		t.Fatalf("import %+v %v", a, err)
	}
}
