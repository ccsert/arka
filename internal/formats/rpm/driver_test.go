package rpm

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/internal/spi"
)

type tag struct {
	id, kind, count uint32
	data            []byte
}

func textTag(id uint32, text string) tag { return tag{id, 6, 1, append([]byte(text), 0)} }
func intTag(id, n uint32) tag {
	return tag{id, 4, 1, binary.BigEndian.AppendUint32(nil, n)}
}
func arrayTag(id uint32, values ...string) tag {
	return tag{id, 8, uint32(len(values)), []byte(strings.Join(values, "\x00") + "\x00")}
}

func headerFixture(tags ...tag) []byte {
	var index, data []byte
	for _, tag := range tags {
		if tag.kind == 4 {
			for len(data)%4 != 0 {
				data = append(data, 0)
			}
		}
		for _, val := range []uint32{tag.id, tag.kind, uint32(len(data)), tag.count} {
			index = binary.BigEndian.AppendUint32(index, val)
		}
		data = append(data, tag.data...)
	}
	out := []byte{0x8e, 0xad, 0xe8, 0x01, 0, 0, 0, 0}
	out = binary.BigEndian.AppendUint32(out, uint32(len(tags)))
	out = binary.BigEndian.AppendUint32(out, uint32(len(data)))
	out = append(out, index...)
	return append(out, data...)
}

func rpmPackage(name, version, release, arch, summary string) []byte {
	return epochPackage(name, version, release, arch, summary, 2)
}

func epochPackage(name, version, release, arch, summary string, epoch uint32) []byte {
	lead := make([]byte, 96)
	copy(lead, []byte{0xed, 0xab, 0xee, 0xdb, 3})
	signature := headerFixture(tag{1004, 7, 3, []byte{1, 2, 3}})
	for len(signature)%8 != 0 {
		signature = append(signature, 0)
	}
	main := headerFixture(textTag(1000, name), textTag(1001, version), textTag(1002, release), intTag(1003, epoch),
		textTag(1004, summary), textTag(1005, "A longer description."), intTag(1009, 800),
		textTag(1014, "MIT"), textTag(1016, "Development"), textTag(1022, arch), intTag(1006, 1_600_000_000),
		arrayTag(1049, "glibc"), intTag(1048, 12), arrayTag(1050, "2.28"), arrayTag(1117, name),
		arrayTag(1118, "/usr/bin/"), intTag(1116, 0),
		intTag(1080, 1_600_000_000), arrayTag(1081, "Ada <ada@example.org>"), arrayTag(1082, "Build fixture"))
	return append(append(append(lead, signature...), main...), []byte("payload data")...)
}

func decodeXML[T any](t *testing.T, data []byte) T {
	t.Helper()
	var document T
	if err := xml.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return document
}

func verifyMetadata(t *testing.T, d *Driver, rt *testRuntime, repo domain.Repository) (repoMD, map[string][]byte) {
	t.Helper()
	m := decodeXML[repoMD](t, request(t, d, rt, repo, "GET", repomdPath, nil, nil, 200).Body.Bytes())
	if m.XMLName.Space != repoNS || len(m.Data) != 3 {
		t.Fatalf("repomd %+v", m)
	}
	open := map[string][]byte{}
	for _, data := range m.Data {
		p := data.Location.Href
		res := request(t, d, rt, repo, "GET", p, nil, nil, 200)
		raw := res.Body.Bytes()
		alias := request(t, d, rt, repo, "GET", "repodata/"+data.Type+".xml.gz", nil, nil, 200).Body.Bytes()
		if !bytes.Equal(raw, alias) || len(raw) != data.Size || !matchesChecksum(data.Checksum, raw) || !strings.Contains(p, data.Checksum.Value) {
			t.Fatalf("compressed %s mismatch: %+v", data.Type, data)
		}
		z, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := io.ReadAll(z)
		_ = z.Close()
		if err != nil || len(plain) != data.OpenSize || !matchesChecksum(data.OpenChecksum, plain) {
			t.Fatalf("uncompressed %s mismatch: %+v %v", data.Type, data, err)
		}
		open[data.Type] = plain
		request(t, d, rt, repo, "HEAD", p, nil, http.Header{"If-None-Match": {res.Header().Get("ETag")}}, 304)
	}
	return m, open
}

func TestRPMHostedMetadataAndDownload(t *testing.T) {
	d, rt := New(), newRuntime()
	repo := repository("host", domain.RepoTypeHosted)
	raw := rpmPackage("my-demo", "1.2", "3.fc40", "x86_64", "Hosted")
	upload := "my-demo-1.2-3.fc40.x86_64.rpm"
	p := "packages/x86_64/" + upload
	request(t, d, rt, repo, "PUT", upload, raw, nil, 201)
	a := rt.assets[repo.ID][p]
	if a.coord.Name != "my-demo" || a.coord.Version != "2:1.2-3.fc40" || !bytes.Contains(a.coord.Attributes, []byte(`"epoch":2`)) {
		t.Fatalf("coordinate %+v", a.coord)
	}
	_, open := verifyMetadata(t, d, rt, repo)
	primary := decodeXML[primaryDoc](t, open["primary"])
	if primary.XMLName.Space != commonNS || primary.Count != 1 {
		t.Fatalf("primary %+v", primary)
	}
	pkg := primary.Packages[0]
	if pkg.Version.Epoch != "2" || pkg.Format.License != "MIT" || pkg.Size.Installed != 800 || pkg.Size.Package != int64(len(raw)) ||
		pkg.Location.Href != p || pkg.Format.HeaderRange.Start != 136 || pkg.Format.HeaderRange.End <= pkg.Format.HeaderRange.Start ||
		len(pkg.Format.Requires) != 1 || pkg.Format.Requires[0].Name != "glibc" || pkg.Format.Requires[0].Flags != "GE" {
		t.Fatalf("primary package %+v", pkg)
	}
	fl := decodeXML[filelistsDoc](t, open["filelists"])
	if fl.XMLName.Space != filelistsNS || fl.Count != 1 || fl.Packages[0].Files[0].Path != "/usr/bin/my-demo" {
		t.Fatalf("filelists %+v", fl)
	}
	other := decodeXML[otherDoc](t, open["other"])
	if other.XMLName.Space != otherNS || other.Count != 1 || other.Packages[0].ID != pkg.Checksum.Value || len(other.Packages[0].Changelogs) != 1 ||
		other.Packages[0].Changelogs[0].Text != "Build fixture" {
		t.Fatalf("other %+v", other)
	}

	download := request(t, d, rt, repo, "GET", p, nil, nil, 200)
	if !bytes.Equal(raw, download.Body.Bytes()) {
		t.Fatal("RPM bytes changed")
	}
	request(t, d, rt, repo, "GET", upload, nil, http.Header{"Range": {"bytes=0-3"}}, 206)
	request(t, d, rt, repo, "GET", p, nil, http.Header{"If-None-Match": {download.Header().Get("ETag")}}, 304)
	request(t, d, presigningRuntime{rt}, repo, "GET", p, nil, nil, 302)
	res, err := d.ReindexRepository(context.Background(), rt, repo)
	if err != nil || res.ArtifactsIndexed != 1 || res.MetadataUpdated != 7 {
		t.Fatalf("reindex %+v %v", res, err)
	}
	for _, name := range []string{repomdPath, "repodata/primary.xml.gz", "repodata/filelists.xml.gz", "repodata/other.xml.gz"} {
		if _, err := rt.HeadAsset(context.Background(), repo, name); err != nil {
			t.Fatal(err)
		}
	}
	request(t, d, rt, repo, "DELETE", p, nil, nil, 204)
	request(t, d, rt, repo, "GET", p, nil, nil, 404)
	rt.block = domain.PermWrite
	request(t, d, rt, repo, "PUT", upload, raw, nil, 403)
	rt.block = domain.PermRead
	request(t, d, rt, repo, "GET", repomdPath, nil, nil, 403)
}

func TestRPMProxyGroupAndImport(t *testing.T) {
	d, rt := New(), newRuntime()
	host := repository("host", domain.RepoTypeHosted)
	proxy := repository("proxy", domain.RepoTypeProxy)
	mirror := repository("remote", domain.RepoTypeHosted)
	private := repository("private", domain.RepoTypeHosted)
	group := repository("group", domain.RepoTypeGroup)
	rt.members = []domain.Repository{host, proxy, private}
	ctx := context.Background()
	raw := rpmPackage("demo", "1.0", "1", "noarch", "Hosted")
	a, err := d.ImportAsset(ctx, rt, host, "nexus/demo-1.0-1.noarch.rpm", "", bytes.NewReader(raw), fmt.Sprintf("%x", sha256.Sum256(raw)))
	if err != nil || a.Path != "packages/noarch/demo-1.0-1.noarch.rpm" {
		t.Fatalf("import %+v %v", a, err)
	}
	request(t, d, rt, mirror, "PUT", "packages/alternate/demo-1.0-1.noarch.rpm", rpmPackage("demo", "1.0", "1", "noarch", "Duplicate"), nil, 201)
	remotePath := "packages/remote-2.0-1.noarch.rpm"
	rt.upstream[remotePath] = rpmPackage("remote", "2.0", "1", "noarch", "Upstream")
	request(t, d, rt, mirror, "PUT", remotePath, rt.upstream[remotePath], nil, 201)
	request(t, d, rt, private, "PUT", "hidden-1.0-1.noarch.rpm", rpmPackage("hidden", "1.0", "1", "noarch", "Private"), nil, 201)
	rt.denied[private.ID] = true

	sources, _, err := d.metadataSources(ctx, rt, mirror, []spi.MetadataMember{spi.MaintenanceMetadataMember(mirror)}, "")
	if err != nil {
		t.Fatal(err)
	}
	files, _, err := buildMetadata(ctx, rt, sources)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.path == repomdPath || hashedMetadata(f.path) {
			rt.upstream[f.path] = f.raw
		}
	}
	request(t, d, rt, proxy, "GET", repomdPath, nil, nil, 200)
	request(t, d, rt, proxy, "GET", "repodata/primary.xml.gz", nil, nil, 200)
	request(t, d, rt, group, "GET", remotePath, nil, nil, 200)
	request(t, d, rt, proxy, "GET", remotePath, nil, nil, 200)
	if rt.fetched[remotePath] != 1 || rt.fetched[repomdPath] != 1 {
		t.Fatalf("proxy cache missed: %+v", rt.fetched)
	}

	_, open := verifyMetadata(t, d, rt, group)
	merged := decodeXML[primaryDoc](t, open["primary"])
	if merged.Count != 2 || merged.Packages[0].Summary != "Hosted" || merged.Packages[1].Summary != "Upstream" ||
		len(merged.Packages[1].Format.Requires) != 1 || !strings.Contains(string(open["filelists"]), "/usr/bin/remote") {
		t.Fatalf("merge %+v", merged)
	}
	request(t, d, rt, proxy, "PUT", "remote-2.0-1.noarch.rpm", rt.upstream[remotePath], nil, 405)
}

func TestRPMParsingFallbackAndMalformedHeaders(t *testing.T) {
	d := New()
	for _, p := range []string{"../x", "a//b", `a\b`, "/x", "a/"} {
		if _, _, err := d.ParsePath(p); err == nil {
			t.Fatalf("accepted path %q", p)
		}
	}
	if _, c, err := d.ParsePath("packages/my-app-1.2-3.fc40.aarch64.rpm"); err != nil || c.Name != "my-app" ||
		c.Namespace != "aarch64" || c.Version != "1.2-3.fc40" {
		t.Fatalf("coordinates %+v %v", c, err)
	}
	lead := make([]byte, 96)
	binary.BigEndian.PutUint32(lead, 0xedabeedb)
	minimal := append(append(lead, headerFixture()...), headerFixture(textTag(1004, "fallback"))...)
	info, err := readRPM(bytes.NewReader(minimal), "test-1.0-1.noarch.rpm")
	if err != nil || info.Name != "test" || info.Arch != "noarch" || info.Summary != "fallback" {
		t.Fatalf("RPM fallback %+v %v", info, err)
	}
	if _, err := readRPM(bytes.NewReader(minimal[:len(minimal)-1]), "test-1.0-1.noarch.rpm"); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatal("truncated header accepted", err)
	}
	minimal[2] = 0xea
	if _, err := readRPM(bytes.NewReader(minimal), "test-1.0-1.noarch.rpm"); !domain.IsCode(err, domain.ErrCodeInvalidInput) {
		t.Fatal("wrong magic accepted", err)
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

func TestSignedRepomdEndpoints(t *testing.T) {
	d := New()
	store := &signingTestStore{}
	signer := signing.NewService(store)
	rt := signingTestRuntime{newRuntime(), signer}
	repo := repository("host", domain.RepoTypeHosted)
	for _, p := range []string{repomdPath + ".asc", repomdPath + ".key", "RPM-GPG-KEY"} {
		request(t, d, rt, repo, "GET", p, nil, nil, 404)
	}
	if _, err := signer.Generate(context.Background(), "Arka RPM", "rsa-2048", &repo.ID); err != nil {
		t.Fatal(err)
	}
	plain := request(t, d, rt, repo, "GET", repomdPath, nil, nil, 200).Body.Bytes()
	key := request(t, d, rt, repo, "GET", repomdPath+".key", nil, nil, 200)
	if key.Header().Get("Content-Type") != "application/pgp-keys" {
		t.Fatal("invalid key media type")
	}
	if alias := request(t, d, rt, repo, "GET", "RPM-GPG-KEY", nil, nil, 200).Body.Bytes(); !bytes.Equal(alias, key.Body.Bytes()) {
		t.Fatal("public key alias differs")
	}
	sig := request(t, d, rt, repo, "GET", repomdPath+".asc", nil, nil, 200)
	if sig.Header().Get("Content-Type") != "application/pgp-signature" {
		t.Fatal("invalid signature media type")
	}
	if err := signing.VerifyDetachedASCII(key.Body.Bytes(), sig.Body.Bytes(), plain); err != nil {
		t.Fatal(err)
	}
}

func TestEpochVariantsKeepIndependentCoordinatesAndIndexEntries(t *testing.T) {
	d, rt := New(), newRuntime()
	repo := repository("epochs", domain.RepoTypeHosted)
	for _, epoch := range []uint32{1, 2} {
		key := fmt.Sprintf("packages/x86_64/epoch-%d/demo-1.0-1.x86_64.rpm", epoch)
		raw := epochPackage("demo", "1.0", "1", "x86_64", "fixture", epoch)
		request(t, d, rt, repo, "PUT", key, raw, nil, 201)
		if v := rt.assets[repo.ID][key].coord.Version; v != fmt.Sprintf("%d:1.0-1", epoch) {
			t.Fatal(v)
		}
	}
	_, open := verifyMetadata(t, d, rt, repo)
	entries := decodeXML[primaryDoc](t, open["primary"]).Packages
	if len(entries) != 2 || entries[0].Version.Epoch == entries[1].Version.Epoch {
		t.Fatalf("missing epoch: %+v", entries)
	}
}
