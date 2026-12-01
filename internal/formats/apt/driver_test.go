package apt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
)

func tarGzip(t testing.TB, name, text string) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(text)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, text); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func debPackage(t testing.TB, name, ver, arch, description string) []byte {
	t.Helper()
	data := fmt.Sprintf("Package: %s\nVersion: %s\nArchitecture: %s\nSection: utils\nPriority: optional\nMaintainer: Ada <ada@example.org>\nDepends: libc6 (>= 2.10)\nInstalled-Size: 12\nHomepage: https://example.org\nDescription: %s\n a continuation\n .\n another paragraph\n", name, ver, arch, description)
	return debWithControl(t, "control.tar.gz", tarGzip(t, "./control", data))
}

func debWithControl(t testing.TB, controlName string, controlData []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	out.WriteString("!<arch>\n")
	for _, member := range []struct {
		name string
		data []byte
	}{
		{"debian-binary", []byte("2.0\n")}, {controlName, controlData}, {"data.tar.gz", tarGzip(t, "./usr/bin/demo", "demo")},
	} {
		fmt.Fprintf(&out, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", member.name+"/", 0, 0, 0, 0644, len(member.data))
		out.Write(member.data)
		if len(member.data)%2 != 0 {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

func ungzip(t *testing.T, data []byte) []byte {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAPTHostedReleaseAndDownload(t *testing.T) {
	d, rt := New(), newRuntime()
	host := repository("host", domain.RepoTypeHosted)
	raw := debPackage(t, "libarka", "1.0-1", "amd64", "primary package")
	request(t, d, rt, host, "PUT", "unused.deb", raw, nil, 201)
	request(t, d, rt, host, "POST", "", debPackage(t, "arka-doc", "1.0", "all", "Docs"), nil, 201)
	p := "pool/main/liba/libarka/libarka_1.0-1_amd64.deb"
	pkg := request(t, d, rt, host, "GET", p, nil, nil, 200)
	if !bytes.Equal(pkg.Body.Bytes(), raw) {
		t.Fatal("package changed")
	}
	request(t, d, presigningRuntime{rt}, host, "GET", p, nil, nil, 302)
	request(t, d, rt, host, "GET", p, nil, http.Header{"Range": {"bytes=0-7"}}, 206)
	request(t, d, rt, host, "HEAD", p, nil, http.Header{"If-None-Match": {pkg.Header().Get("ETag")}}, 304)
	a := rt.assets[host.ID][p]
	if a.coord.Name != "libarka" || !bytes.Contains(a.coord.Attributes, []byte("installed-size")) {
		t.Fatalf("coordinate %+v", a.coord)
	}

	base := "dists/stable/"
	release := request(t, d, rt, host, "GET", base+"Release", nil, nil, 200).Body.String()
	if !strings.Contains(release, "Suite: stable") {
		t.Fatal("invalid Release")
	}
	// Unsigned Hosted repositories must return 404 on InRelease so apt-get falls back cleanly to Release.
	request(t, d, rt, host, "GET", base+"InRelease", nil, nil, 404)
	binary := "main/binary-amd64/Packages"
	plain := request(t, d, rt, host, "GET", base+binary, nil, nil, 200)
	compressed := request(t, d, rt, host, "GET", base+binary+".gz", nil, nil, 200).Body.Bytes()
	if !bytes.Equal(ungzip(t, compressed), plain.Body.Bytes()) {
		t.Fatal("gzip does not encode Packages")
	}
	control := parseControl(plain.Body.Bytes())
	if len(control) != 2 || control[0]["architecture"] != "all" || control[1]["filename"] != p ||
		control[1]["sha256"] != a.meta.SHA256 || control[1]["md5sum"] != a.meta.MD5 ||
		control[1]["description"] != "primary package\n a continuation\n .\n another paragraph" ||
		control[1]["depends"] != "libc6 (>= 2.10)" {
		t.Fatalf("bad Packages index: %+v", control)
	}
	releaseFields := parseControl([]byte(release))[0]
	for name, data := range map[string][]byte{binary: plain.Body.Bytes(), binary + ".gz": compressed} {
		for key, hash := range map[string]string{"md5sum": fmt.Sprintf("%x", md5.Sum(data)), "sha1": fmt.Sprintf("%x", sha1.Sum(data)), "sha256": fmt.Sprintf("%x", sha256.Sum256(data))} {
			if !strings.Contains(releaseFields[key], fmt.Sprintf("%s %d %s", hash, len(data), name)) {
				t.Fatalf("%s %s not in Release", key, name)
			}
		}
	}
	request(t, d, rt, host, "GET", base+binary, nil, http.Header{"If-None-Match": {plain.Header().Get("ETag")}}, 304)
	res, err := d.ReindexRepository(context.Background(), rt, host)
	if err != nil || res.ArtifactsIndexed != 2 || res.MetadataUpdated != 3 {
		t.Fatalf("reindex %+v %v", res, err)
	}
	if got := rt.assets[host.ID][base+binary+".gz"].body; !bytes.Equal(got, compressed) {
		t.Fatal("materialized gzip differs")
	}
	request(t, d, rt, host, "DELETE", p, nil, nil, 204)
	request(t, d, rt, host, "GET", p, nil, nil, 404)
	rt.block = domain.PermWrite
	request(t, d, rt, host, "PUT", "unused.deb", raw, nil, 403)
	rt.block = domain.PermRead
	request(t, d, rt, host, "HEAD", base+"Release", nil, nil, 403)
}

func TestAPTProxyGroupAndImport(t *testing.T) {
	d, rt := New(), newRuntime()
	host := repository("host", domain.RepoTypeHosted)
	proxy := repository("proxy", domain.RepoTypeProxy)
	private := repository("private", domain.RepoTypeHosted)
	group := repository("group", domain.RepoTypeGroup)
	rt.members = []domain.Repository{host, proxy, private}
	p := "pool/main/a/arka/arka_1_amd64.deb"
	raw := debPackage(t, "arka", "1", "amd64", "hosted")
	imported, err := d.ImportAsset(context.Background(), rt, host, p, "", bytes.NewReader(raw), fmt.Sprintf("%x", sha256.Sum256(raw)))
	if err != nil || imported.Path != p {
		t.Fatalf("import %+v %v", imported, err)
	}
	request(t, d, rt, private, "PUT", "hidden.deb", debPackage(t, "hidden", "1", "amd64", "secret"), nil, 201)
	rt.denied[private.ID] = true
	proxyPath := "pool/main/r/remote/remote_1_amd64.deb"
	index := "dists/stable/main/binary-amd64/Packages"
	upstream := gzipBytes([]byte("Package: arka\nVersion: 1\nArchitecture: amd64\nFilename: pool/main/f/foreign.deb\nDescription: proxy duplicate\n\nPackage: remote\nVersion: 1\nArchitecture: amd64\nFilename: " + proxyPath + "\nDescription: upstream\n\n"))
	rt.upstream[index+".gz"] = upstream
	byHash := "dists/stable/main/binary-amd64/by-hash/SHA256/" + strings.Repeat("a", 64)
	rt.upstream[byHash] = []byte("upstream by-hash index")
	if got := request(t, d, rt, proxy, "GET", byHash, nil, nil, 200).Body.String(); got != "upstream by-hash index" {
		t.Fatalf("proxy altered by-hash index: %s", got)
	}
	rt.upstream[index+".xz"] = []byte("upstream xz index")
	request(t, d, rt, proxy, "GET", index+".xz", nil, nil, 200)
	rt.upstream["dists/stable/Release"] = []byte("Architectures: amd64\nComponents: main\n")
	rt.upstream[proxyPath] = debPackage(t, "remote", "1", "amd64", "upstream")
	if got := request(t, d, rt, proxy, "GET", index+".gz", nil, nil, 200).Body.Bytes(); !bytes.Equal(got, upstream) {
		t.Fatal("proxy altered Packages.gz")
	}
	list := parseControl(request(t, d, rt, group, "GET", index, nil, nil, 200).Body.Bytes())
	if len(list) != 2 || list[0]["description"] != "hosted\n a continuation\n .\n another paragraph" || list[1]["package"] != "remote" {
		t.Fatalf("group merge %+v", list)
	}
	request(t, d, rt, group, "GET", proxyPath, nil, nil, 200)
	request(t, d, rt, proxy, "GET", proxyPath, nil, nil, 200)
	if rt.fetched[proxyPath] != 1 || rt.fetched[index+".gz"] != 1 {
		t.Fatalf("proxy cache missed: %+v", rt.fetched)
	}
	request(t, d, rt, group, "GET", "dists/stable/Release", nil, nil, 200)
	request(t, d, rt, proxy, "PUT", "remote.deb", raw, nil, 405)
}

func TestAPTPathsAndInvalidXZ(t *testing.T) {
	d := New()
	for _, p := range []string{"../x", "a//b", `a\b`, "/x", "a/"} {
		if _, _, err := d.ParsePath(p); err == nil {
			t.Fatalf("accepted unsafe path %q", p)
		}
	}
	if _, c, err := d.ParsePath("pool/main/a/arka/arka_2:1.0-1_arm64.deb"); err != nil || c.Version != "2:1.0-1" || c.Namespace != "arm64" {
		t.Fatalf("coordinate %+v %v", c, err)
	}
	var xz bytes.Buffer
	xz.WriteString("!<arch>\n")
	fmt.Fprintf(&xz, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", "control.tar.xz/", 0, 0, 0, 0644, 6)
	xz.Write([]byte{0xfd, '7', 'z', 'X', 'Z', 0})
	if _, err := readDeb(bytes.NewReader(xz.Bytes()), "example_1.0_arm64.deb"); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatalf("expected rejection for a truncated control.tar.xz, got %v", err)
	}
}

type signingTestStore struct {
	spi.SecurityStore
	key domain.SigningKey
}

func (s *signingTestStore) CreateSigningKey(_ context.Context, key domain.SigningKey) (domain.SigningKey, error) {
	s.key = key
	return key, nil
}

func (s *signingTestStore) GetActiveSigningKeyForRepo(context.Context, domain.RepoID) (domain.SigningKey, error) {
	if s.key.ID.IsZero() {
		return domain.SigningKey{}, domain.NotFound("key not found")
	}
	return s.key, nil
}

type signingTestRuntime struct {
	*testRuntime
	spi.MetadataSigner
}

func TestSignedReleaseEndpoints(t *testing.T) {
	d := New()
	store := &signingTestStore{}
	signer := signing.NewService(store)
	rt := signingTestRuntime{newRuntime(), signer}
	repo := repository("host", domain.RepoTypeHosted)
	request(t, d, rt, repo, "PUT", "demo.deb", debPackage(t, "demo", "1", "amd64", "demo"), nil, 201)
	base := "dists/stable/"
	for _, p := range []string{base + "InRelease", base + "Release.gpg", "key.gpg", "public.gpg"} {
		request(t, d, rt, repo, "GET", p, nil, nil, 404)
	}
	if _, err := signer.Generate(context.Background(), "Arka APT", "rsa-2048", &repo.ID); err != nil {
		t.Fatal(err)
	}
	release := request(t, d, rt, repo, "GET", base+"Release", nil, nil, 200).Body.Bytes()
	key := request(t, d, rt, repo, "GET", "key.gpg", nil, nil, 200).Body.Bytes()
	if alias := request(t, d, rt, repo, "GET", "public.gpg", nil, nil, 200).Body.Bytes(); !bytes.Equal(alias, key) {
		t.Fatal("public key alias differs")
	}
	clear := request(t, d, rt, repo, "GET", base+"InRelease", nil, nil, 200)
	if clear.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal("invalid InRelease media type")
	}
	if err := signing.VerifyClearsign(key, clear.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	detached := request(t, d, rt, repo, "GET", base+"Release.gpg", nil, nil, 200)
	if detached.Header().Get("Content-Type") != "application/pgp-signature" {
		t.Fatal("invalid detached signature media type")
	}
	if err := signing.VerifyDetachedASCII(key, detached.Body.Bytes(), release); err != nil {
		t.Fatal(err)
	}
}
