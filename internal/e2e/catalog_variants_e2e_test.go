package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresCatalogVariants(t *testing.T) {
	f := newV10Fixture(t, "arka-catalog-variants", catalogDrivers()...)
	c := f.server(t)
	type sample struct {
		path, key, value string
		data             []byte
	}
	apk := func(arch string) sample {
		data := append(migrationTarGzip(t, ".SIGN.RSA.fixture", "fixture"), migrationTarGzip(t, ".PKGINFO", "pkgname = demo\npkgver = 1.0-r0\narch = "+arch+"\npkgdesc = example\nsize = 13\n")...)
		data = append(data, migrationTarGzip(t, "usr/bin/demo", arch)...)
		return sample{"v3.20/main/" + arch + "/demo-1.0-r0.apk", "arch", arch, data}
	}
	conda := func(dir, build string) sample {
		data := buildZipFixture(t, "info/index.json", fmt.Sprintf(`{"name":"demo","version":"1!1.0","build":%q,"build_number":%s,"subdir":%q}`, build, build, dir))
		return sample{dir + "/demo-1!1.0-" + build + ".conda", "build", build, data}
	}
	for _, row := range []struct {
		format string
		files  []sample
	}{
		{"conan", []sample{
			{"v2/conans/pkg/1.0/_/_/revisions/r1/packages/pkg1/revisions/p1/files/conan_package.tgz", "rrev", "r1", []byte("first")},
			{"v2/conans/pkg/1.0/_/_/revisions/r2/packages/pkg2/revisions/p2/files/conan_package.tgz", "prev", "p2", []byte("second")}}},
		{"go", []sample{{"example.com/demo/@v/v1.0.0.info", "file", "v1.0.0.info", []byte("info")}, {"example.com/demo/@v/v1.0.0.zip", "file", "v1.0.0.zip", []byte("archive")}}},
		{"conda", []sample{conda("linux-64", "10"), conda("noarch", "2")}},
		{"alpine", []sample{apk("x86_64"), apk("aarch64")}},
		{"terraform", []sample{{"modules/example/demo/aws/1.0.0/demo.zip", "kind", "modules", []byte("module")}, {"providers/example/demo/1.0.0/terraform-provider-demo_1.0.0_linux_amd64.zip", "arch", "amd64", []byte("provider")}}},
	} {
		t.Run(row.format, func(t *testing.T) {
			created, err := c.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "variants-" + row.format, Format: row.format, Type: "hosted"})
			mustV10(t, err)
			repo, err := f.store.GetRepositoryByName(f.ctx, created.Name)
			mustV10(t, err)
			driver, _ := f.kernel.Formats().Get(row.format)
			var paths []string
			for _, file := range row.files {
				a, err := driver.ImportAsset(f.ctx, f.kernel, repo, file.path, "", bytes.NewReader(file.data), sha256Hex(file.data))
				mustV10(t, err)
				paths = append(paths, a.Path)
			}
			var ids []string
			for i, file := range row.files {
				d, err := c.GetRepositoryAssetDetail(f.ctx, created.ID, &client.GetRepositoryAssetDetailParams{Path: paths[i]})
				mustV10(t, err)
				var attrs map[string]json.RawMessage
				if d.Artifact == nil || json.Unmarshal(d.Artifact.Attributes, &attrs) != nil || string(attrs[file.key]) != fmt.Sprintf("%q", file.value) {
					t.Fatalf("wrong variant %s: %+v", file.path, d.Artifact)
				}
				ids = append(ids, d.Artifact.ID)
			}
			if (ids[0] != ids[1]) != (row.format == "terraform") {
				t.Fatalf("unexpected release grouping: %v", ids)
			}
			if row.format == "conda" {
				page, err := c.ListRepositoryAssets(f.ctx, created.ID, &client.ListRepositoryAssetsParams{Order: new("version"), Limit: new(1)})
				mustV10(t, err)
				if page.Total != 2 || page.Items[0].Path != paths[0] {
					t.Fatalf("build 10 should precede 2: %+v", page)
				}
			}
			if row.format == "go" {
				p, err := c.PreviewDirectoryDelete(f.ctx, created.ID, api.PreviewDirectoryDeleteRequest{Prefix: "example.com/demo/@v"})
				mustV10(t, err)
				if p.MatchedCount != 2 || p.CompanionCount != 1 || !p.Allowed {
					t.Fatalf("unexpected preview %+v", p)
				}
			}
			mustV10(t, c.DeleteRepositoryAsset(f.ctx, created.ID, &client.DeleteRepositoryAssetParams{Path: paths[0]}))
			kept, err := c.GetRepositoryAssetDetail(f.ctx, created.ID, &client.GetRepositoryAssetDetailParams{Path: paths[1]})
			mustV10(t, err)
			if kept.Asset.SHA256 != sha256Hex(row.files[1].data) {
				t.Fatal("deleting one variant changed another")
			}
		})
	}
}
