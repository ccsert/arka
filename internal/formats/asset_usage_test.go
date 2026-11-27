package formats_test

import (
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/alpine"
	"github.com/ccsert/arka/internal/formats/ansible"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/cargo"
	"github.com/ccsert/arka/internal/formats/cocoapods"
	"github.com/ccsert/arka/internal/formats/composer"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/conda"
	"github.com/ccsert/arka/internal/formats/cran"
	"github.com/ccsert/arka/internal/formats/gitlfs"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/hex"
	"github.com/ccsert/arka/internal/formats/huggingface"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/nuget"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/ohpm"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/formats/rubygems"
	"github.com/ccsert/arka/internal/formats/swift"
	"github.com/ccsert/arka/internal/formats/terraform"
	"github.com/ccsert/arka/internal/spi"
)

func TestAssetUsageSnippets(t *testing.T) {
	tests := []struct {
		driver                                             spi.FormatDriver
		path, namespace, name, version, command, reference string
	}{
		{alpine.New(), "v3.20/main/noarch/demo-1.2.3-r0.apk", "", "demo", "1.2.3-r0", "apk add", "demo=1.2.3-r0"},
		{ansible.New(), "collections/acme/demo/1.2.3/acme-demo-1.2.3.tar.gz", "acme", "demo", "1.2.3", "ansible-galaxy collection install", "acme.demo:1.2.3"},
		{apt.New(), "pool/main/demo_1.2.3_amd64.deb", "amd64", "demo", "1.2.3", "apt-get install", "demo:amd64=1.2.3"},
		{cargo.New(), "api/v1/crates/demo/1.2.3/download", "", "demo", "1.2.3", "cargo add", "demo@=1.2.3"},
		{cocoapods.New(), "pods/Demo/1.2.3/Demo-1.2.3.tar.gz", "", "Demo", "1.2.3", "pod \"Demo\"", "1.2.3"},
		{composer.New(), "dists/acme/demo/1.2.3.zip", "acme", "demo", "1.2.3", "composer require", "acme/demo:1.2.3"},
		{conan.New(), "conans/demo/1.2.3/_/_/revisions/r1/files/conanfile.py", "_/_", "demo", "1.2.3", "conan install", "demo/1.2.3#r1"},
		{conda.New(), "noarch/demo-1.2.3-py_0.conda", "", "demo", "1.2.3", "conda install", "demo=1.2.3=py_0"},
		{cran.New(), "src/contrib/demo_1.2.3.tar.gz", "", "demo", "1.2.3", "install.packages", "demo_1.2.3.tar.gz"},
		{gitlfs.New(), "objects/aa/aa/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "", "", "", "curl -fLO", "/objects/aa/aa/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		{golang.New(), "example.test/demo/@v/v1.2.3.zip", "example.test/demo", "demo", "v1.2.3", "go get", "example.test/demo@v1.2.3"},
		{helm.New(), "charts/demo-1.2.3.tgz", "", "demo", "1.2.3", "helm install", "1.2.3"},
		{hex.New(), "tarballs/demo-1.2.3.tar", "", "demo", "1.2.3", "repo: \"arka\"", "== 1.2.3"},
		{huggingface.New(), "models/acme/demo/resolve/v1/nested/tokenizer.json", "acme", "demo", "v1", "hf download", "nested/tokenizer.json"},
		{maven.New(), "com/acme/demo/1.2.3/demo-1.2.3.jar", "com.acme", "demo", "1.2.3", "implementation", "com.acme:demo:1.2.3"},
		{npm.New(), "@acme/demo/-/demo-1.2.3.tgz", "@acme", "demo", "1.2.3", "npm install", "@acme/demo@1.2.3"},
		{nuget.New(), "v3-flatcontainer/demo/1.2.3/demo.1.2.3.nupkg", "", "demo", "1.2.3", "dotnet add package", "v3/index.json"},
		{oci.New(), "manifests/tags/team/demo/1.2.3", "team/demo", "team/demo", "1.2.3", "docker pull", "repo.example/packages/team/demo:1.2.3"},
		{ohpm.New(), "@acme/demo/-/demo-1.2.3.har", "acme", "demo", "1.2.3", "ohpm install", "@acme/demo@1.2.3"},
		{pub.New(), "packages/demo/versions/1.2.3.tar.gz", "", "demo", "1.2.3", "dart pub add", "demo:1.2.3"},
		{pypi.New(), "packages/demo-1.2.3.tar.gz", "", "demo", "1.2.3", "uv pip install", "demo==1.2.3"},
		{raw.New(), "releases/demo's [1] #a.txt", "", "", "", "wget --", "/releases/demo%27s%20%5B1%5D%20%23a.txt"},
		{rpm.New(), "packages/noarch/demo-1.2.3-1.noarch.rpm", "noarch", "demo", "1.2.3-1", "dnf install", "demo-1.2.3-1.noarch.rpm"},
		{rubygems.New(), "gems/demo-1.2.3.gem", "", "demo", "1.2.3", "gem install", "1.2.3"},
		{swift.New(), "packages/acme/demo/1.2.3/demo-1.2.3.zip", "acme", "demo", "1.2.3", ".package(id: \"acme.demo\"", "1.2.3"},
		{terraform.New(), "modules/acme/demo/aws/1.2.3/demo.zip", "acme", "demo", "1.2.3", "module \"arka_module\"", "/modules/acme/demo/aws/1.2.3/demo.zip"},
	}
	for _, tt := range tests {
		t.Run(tt.driver.Descriptor().Name, func(t *testing.T) {
			provider, ok := tt.driver.(spi.AssetUsageProvider)
			if !ok {
				t.Fatal("driver does not implement AssetUsageProvider")
			}
			repo := domain.Repository{Name: "packages", Format: tt.driver.Descriptor().Name}
			asset := domain.Asset{Path: tt.path}
			var artifact *domain.Artifact
			if tt.name != "" {
				artifact = &domain.Artifact{Namespace: tt.namespace, Name: tt.name, Version: tt.version}
			}
			snippets := provider.AssetUsageSnippets("https://repo.example", repo, asset, artifact)
			for _, snippet := range snippets {
				if strings.Contains(snippet.Content, tt.command) && strings.Contains(snippet.Content, tt.reference) {
					return
				}
			}
			t.Fatalf("no snippet contains %q and %q: %+v", tt.command, tt.reference, snippets)
		})
	}
}
