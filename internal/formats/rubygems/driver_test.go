package rubygems

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func gzipBytes(t *testing.T, content []byte) []byte {
	t.Helper()
	var raw bytes.Buffer
	writer := gzip.NewWriter(&raw)
	if _, err := writer.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func makeGem(t *testing.T, name, version, platform string) []byte {
	t.Helper()
	meta := fmt.Sprintf(`--- !ruby/object:Gem::Specification
name: %s
version: !ruby/object:Gem::Version
  version: '%s'
platform: %s
authors:
- Example Developer
summary: An example gem
dependencies:
- !ruby/object:Gem::Dependency
  name: rack
  requirement: !ruby/object:Gem::Requirement
    requirements:
    - - '>='
      - !ruby/object:Gem::Version
        version: '1.0'
    - - '<'
      - !ruby/object:Gem::Version
        version: '3.0'
  type: :runtime
  version_requirements: !ruby/object:Gem::Requirement
    requirements:
    - - '>='
      - !ruby/object:Gem::Version
        version: '1.0'
- !ruby/object:Gem::Dependency
  name: rake
  requirement: !ruby/object:Gem::Requirement
    requirements:
    - - '>='
      - !ruby/object:Gem::Version
        version: '0'
  type: :development
required_ruby_version: !ruby/object:Gem::Requirement
  requirements:
  - - '>='
    - !ruby/object:Gem::Version
      version: '2.7'
`, name, version, platform)
	var tarData bytes.Buffer
	payload := tar.NewWriter(&tarData)
	data := []byte("module Example; end\n")
	if err := payload.WriteHeader(&tar.Header{Name: "lib/example.rb", Mode: 0644, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := payload.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := payload.Close(); err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	writer := tar.NewWriter(&raw)
	for _, entry := range []struct {
		path string
		data []byte
	}{{"metadata.gz", gzipBytes(t, []byte(meta))}, {"data.tar.gz", gzipBytes(t, tarData.Bytes())}} {
		if err := writer.WriteHeader(&tar.Header{Name: entry.path, Mode: 0644, Size: int64(len(entry.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}

func TestHostedRubyGemsProtocol(t *testing.T) {
	rt, repo := newRuntime(), testRepo("ruby", domain.RepoTypeHosted)
	body := makeGem(t, "hello-world", "1.0", "ruby")
	request(t, rt, repo, "POST", "api/v1/gems", bytes.NewReader(body), false, 403)
	w := request(t, rt, repo, "POST", "api/v1/gems", bytes.NewReader(body), true, 200)
	if !strings.Contains(w.Body.String(), "Successfully registered gem: hello-world") {
		t.Fatal(w.Body)
	}
	info := request(t, rt, repo, "GET", "info/hello-world", nil, false, 200)
	if !strings.Contains(info.Body.String(), "rack:>= 1.0&< 3.0|checksum:") || !strings.Contains(info.Body.String(), ",ruby:>= 2.7") ||
		strings.Contains(info.Body.String(), "rake") {
		t.Fatal(info.Body)
	}
	w = request(t, rt, repo, "GET", "versions", nil, false, 200)
	if !strings.Contains(w.Body.String(), fmt.Sprintf("hello-world 1.0 %x", md5.Sum(info.Body.Bytes()))) {
		t.Fatal(w.Body)
	}
	request(t, rt, repo, "GET", "versions", nil, false, 206, "Range", "bytes=1-2")
	request(t, rt, repo, "HEAD", "versions", nil, false, 304, "If-None-Match", w.Header().Get("ETag"))
	w = request(t, rt, repo, "GET", "specs.4.8.gz", nil, false, 200)
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	magic := make([]byte, 2)
	_, err = io.ReadFull(z, magic)
	z.Close()
	if err != nil || !bytes.Equal(magic, []byte{4, 8}) {
		t.Fatalf("Marshal magic %x: %v", magic, err)
	}
	w = request(t, rt, repo, "GET", "api/v1/gems/hello-world.json", nil, false, 200)
	if !strings.Contains(w.Body.String(), "Example Developer") || !strings.Contains(w.Body.String(), `"development":[{`) {
		t.Fatal(w.Body)
	}
	w = request(t, rt, repo, "GET", "api/v1/dependencies?gems=hello-world", nil, false, 200)
	if !strings.Contains(w.Body.String(), `"number":"1.0"`) {
		t.Fatal(w.Body)
	}
	w = request(t, rt, repo, "GET", "gems/hello-world-1.0.gem", nil, false, 200)
	if !bytes.Equal(w.Body.Bytes(), body) || !rt.writeOptions.AllowPresignRedirect {
		t.Fatal("gem download did not preserve original bytes or presign option")
	}
	quick := request(t, rt, repo, "GET", "quick/Marshal.4.8/hello-world-1.0.gemspec.rz", nil, false, 200)
	if len(quick.Body.Bytes()) == 0 {
		t.Fatal("quick gemspec response was empty")
	}
	result, err := New().ReindexRepository(t.Context(), rt, repo)
	if err != nil || result.MetadataUpdated != 4 || result.ArtifactsIndexed != 1 || len(rt.assets[repo.ID]) != 5 {
		t.Fatalf("reindex %+v %v", result, err)
	}
	request(t, rt, repo, "DELETE", "api/v1/gems/yank", strings.NewReader(url.Values{"gem_name": {"hello-world"}, "version": {"1.0"}}.Encode()), true, 200, "Content-Type", "application/x-www-form-urlencoded")
	request(t, rt, repo, "GET", "gems/hello-world-1.0.gem", nil, false, 404)
	request(t, rt, repo, "GET", "info/hello-world", nil, false, 404)
	request(t, rt, repo, "GET", "quick/Marshal.4.8/hello-world-1.0.gemspec.rz", nil, false, 404)
}

func TestRubyGemsProxyAndGroup(t *testing.T) {
	rt := newRuntime()
	local, proxy, group := testRepo("local", domain.RepoTypeHosted), testRepo("proxy", domain.RepoTypeProxy), testRepo("group", domain.RepoTypeGroup)
	rt.members = []domain.Repository{local, proxy}
	body := makeGem(t, "sample", "1.0", "x86_64-linux")
	path := "gems/sample-1.0-x86_64-linux.gem"
	request(t, rt, local, "PUT", path, bytes.NewReader(body), true, 200)
	rt.upstream["gems/sample-2.0.gem"] = makeGem(t, "sample", "2.0", "ruby")
	rt.upstream["names"] = []byte("---\nsample\nother\n")
	rt.upstream["info/sample"] = []byte("---\n1.0-x86_64-linux rack:>= 2|checksum:upstream-conflict\n2.0 |checksum:upstream\n")
	rt.upstream["info/other"] = []byte("opaque: header\n---\n2.0 |checksum:remote2\n1.0 |checksum:remote1\n")
	rt.upstream["versions"] = []byte(fmt.Sprintf("created_at: fixture\n---\nsample 1.0-x86_64-linux,2.0 %x\nother 2.0,1.0 %x\n", md5.Sum(rt.upstream["info/sample"]), md5.Sum(rt.upstream["info/other"])))
	legacy, err := encodeSpecs([]legacySpec{{"sample", "2.0", "ruby"}, {"sample", "1.0", "x86_64-linux"}})
	if err != nil {
		t.Fatal(err)
	}
	rt.upstream["specs.4.8.gz"] = legacy
	request(t, rt, proxy, "GET", "specs.4.8.gz", nil, false, 200)
	if !rt.deref[len(rt.deref)-1].Mutable {
		t.Fatal("legacy specs did not use metadata TTL")
	}
	info := request(t, rt, group, "GET", "info/sample", nil, false, 200)
	if strings.Contains(info.Body.String(), "upstream-conflict") || !strings.Contains(info.Body.String(), "2.0 |checksum:upstream") {
		t.Fatal(info.Body)
	}
	other := request(t, rt, group, "GET", "info/other", nil, false, 200)
	versions := request(t, rt, group, "GET", "versions", nil, false, 200)
	for _, want := range []string{fmt.Sprintf("sample 1.0-x86_64-linux,2.0 %x", md5.Sum(info.Body.Bytes())), fmt.Sprintf("other 1.0,2.0 %x", md5.Sum(other.Body.Bytes()))} {
		if !strings.Contains(versions.Body.String(), want) {
			t.Fatalf("missing %s in %s", want, versions.Body)
		}
	}
	request(t, rt, group, "GET", "gems/sample-2.0.gem", nil, false, 200)
	rt.upstream["quick/Marshal.4.8/sample-2.0.gemspec.rz"] = []byte("upstream-quick-gemspec")
	request(t, rt, group, "GET", "quick/Marshal.4.8/sample-1.0-x86_64-linux.gemspec.rz", nil, false, 200)
	quickRemote := request(t, rt, group, "GET", "quick/Marshal.4.8/sample-2.0.gemspec.rz", nil, false, 200)
	if quickRemote.Body.String() != "upstream-quick-gemspec" {
		t.Fatalf("unexpected remote quick gemspec: %q", quickRemote.Body.String())
	}
	w := request(t, rt, group, "GET", "specs.4.8.gz", nil, false, 200)
	specs, err := decodeSpecs(w.Body.Bytes())
	if err != nil || len(specs) != 2 {
		t.Fatalf("group specs %+v %v", specs, err)
	}
	rt.denied[proxy.ID] = true
	request(t, rt, group, "GET", "gems/sample-2.0.gem", nil, false, 404)
	rt.denied[group.ID] = true
	request(t, rt, group, "GET", "versions", nil, false, 403)
}

func TestRubyGemsImportAndVersions(t *testing.T) {
	d := New()
	for _, invalid := range []string{"", "gems/../a.gem", "gems//a.gem", "gems/no-version.gem", "gems/foo\\-1.0.gem"} {
		if _, _, err := d.ParsePath(invalid); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	rt, repo := newRuntime(), testRepo("hosted", domain.RepoTypeHosted)
	body := makeGem(t, "example", "1.0.rc1", "ruby")
	asset, err := d.ImportAsset(t.Context(), rt, repo, "nexus/example.gem", "application/octet-stream", bytes.NewReader(body), "")
	if err != nil || asset.Path != "gems/example-1.0.rc1.gem" {
		t.Fatalf("import: %s %v", asset.Path, err)
	}
	for _, version := range []string{"1.2", "1.10"} {
		request(t, rt, repo, "POST", "api/v1/gems", bytes.NewReader(makeGem(t, "example", version, "ruby")), true, 200)
	}
	for path, want := range map[string]string{"prerelease_specs.4.8.gz": "1.0.rc1", "latest_specs.4.8.gz": "1.10"} {
		w := request(t, rt, repo, "GET", path, nil, false, 200)
		specs, err := decodeSpecs(w.Body.Bytes())
		if err != nil || len(specs) != 1 || specs[0].version != want {
			t.Fatalf("%s returned %+v, %v", path, specs, err)
		}
	}
}

func TestRubyMarshalInteroperability(t *testing.T) {
	ruby, err := exec.LookPath("ruby")
	if err != nil {
		t.Skip("Ruby interpreter unavailable")
	}
	want := legacySpec{"my-gem", "1.2.3.pre", "ruby"}
	encoded, err := encodeSpecs([]legacySpec{want})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), ruby, "-rrubygems", "-rzlib", "-e",
		`STDIN.binmode; a=Marshal.load(Zlib::GzipReader.new(STDIN).read); abort "bad specs" unless a == [["my-gem", Gem::Version.new("1.2.3.pre"), "ruby"]]`)
	cmd.Stdin = bytes.NewReader(encoded)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Ruby rejected generated specs: %v %s", err, raw)
	}
	cmd = exec.CommandContext(t.Context(), ruby, "-rrubygems", "-rzlib", "-e",
		`STDOUT.binmode; a=["my-gem", Gem::Version.new("1.2.3.pre"), "ruby"]; z=Zlib::GzipWriter.new(STDOUT); z.write(Marshal.dump([a,a.dup])); z.close`)
	fromRuby, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := decodeSpecs(fromRuby)
	if err != nil || len(rows) != 2 || rows[0] != want || rows[1] != want {
		t.Fatalf("decoding Ruby specs %+v %v", rows, err)
	}
	quickRaw, err := encodeQuickGemspec(gemspec{
		Name:     "hello-world",
		Version:  "1.0.2",
		Platform: "ruby",
		Summary:  "An example gem",
		Authors:  []string{"Example Developer"},
		Dependencies: []dependency{
			{Name: "rack", Requirements: []string{">= 1.0", "< 3.0"}, Type: "runtime"},
			{Name: "rake", Requirements: []string{">= 0"}, Type: "development"},
		},
		RequiredRuby: []string{">= 2.7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd = exec.CommandContext(t.Context(), ruby, "-rrubygems", "-rzlib", "-e", `
STDIN.binmode
spec = Marshal.load(Zlib::Inflate.inflate(STDIN.read))
abort "wrong class: #{spec.class}" unless spec.is_a?(Gem::Specification)
abort "bad name: #{spec.name}" unless spec.name == "hello-world"
abort "bad version: #{spec.version}" unless spec.version.to_s == "1.0.2"
abort "bad summary: #{spec.summary}" unless spec.summary == "An example gem"
abort "bad authors: #{spec.authors.inspect}" unless spec.authors == ["Example Developer"]
abort "bad ruby req: #{spec.required_ruby_version}" unless spec.required_ruby_version.to_s == ">= 2.7"
deps = spec.dependencies.map { |d| [d.name, d.type, d.requirement.as_list.sort] }
abort "bad deps: #{deps.inspect}" unless deps == [["rack", :runtime, ["< 3.0", ">= 1.0"]], ["rake", :development, [">= 0"]]]
`)
	cmd.Stdin = bytes.NewReader(quickRaw)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Ruby rejected generated quick gemspec: %v %s", err, raw)
	}

	if gemCLI, err := exec.LookPath("gem"); err == nil {
		rt, repo := newRuntime(), testRepo("ruby-cli", domain.RepoTypeHosted)
		gemBody := makeGem(t, "hello-world", "1.0.2", "ruby")
		request(t, rt, repo, "POST", "api/v1/gems", bytes.NewReader(gemBody), true, 200)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rel := strings.TrimPrefix(r.URL.Path, "/")
			New().Serve(w, r, spi.ProtocolRequest{
				Repository: repo,
				RelPath:    rel,
				BaseURL:    "http://" + r.Host,
				Principal:  domain.Principal{},
			}, rt)
		}))
		defer srv.Close()

		dir := t.TempDir()
		fetchCmd := exec.CommandContext(t.Context(), gemCLI, "fetch", "--clear-sources", "--source", srv.URL, "hello-world")
		fetchCmd.Dir = dir
		fetchCmd.Env = append(os.Environ(), "HOME="+dir, "GEM_HOME="+filepath.Join(dir, "gem_home"), "GEM_SPEC_CACHE="+filepath.Join(dir, "spec_cache"))
		if out, err := fetchCmd.CombinedOutput(); err != nil {
			t.Fatalf("gem fetch failed: %v\n%s", err, out)
		}
		got, err := os.ReadFile(filepath.Join(dir, "hello-world-1.0.2.gem"))
		if err != nil {
			t.Fatalf("read fetched gem: %v", err)
		}
		if !bytes.Equal(got, gemBody) {
			t.Fatalf("fetched gem mismatch: got %d bytes, want %d", len(got), len(gemBody))
		}
	}
}
