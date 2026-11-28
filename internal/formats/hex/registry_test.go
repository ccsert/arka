package hex

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestHexRegistryWire(t *testing.T) {
	t.Run("names", func(t *testing.T) {
		index := registryIndex{"demo": {"1.0.0": 0}}
		// Names{repository: "local", packages: [Package{name: "demo"}]}.
		want, _ := hex.DecodeString("12056c6f63616c0a060a0464656d6f")
		if got := encodeRegistryIndex("local", "names", index); !bytes.Equal(got, want) {
			t.Fatalf("names payload: %x", got)
		}
	})
	t.Run("versions", func(t *testing.T) {
		index := registryIndex{"demo": {"1.0.0": versionAdvisory, "2.0.0": versionRetired}}
		// Versions with the advisory on position 0 and the retirement on position 1.
		want, _ := hex.DecodeString("12056c6f63616c0a1a0a0464656d6f1205312e302e301205322e302e301a01012a0100")
		if got := encodeRegistryIndex("local", "versions", index); !bytes.Equal(got, want) {
			t.Fatalf("versions payload: %x", got)
		}
		if got, err := decodeRegistryVersions(want, "local"); err != nil || !reflect.DeepEqual(got, index) {
			t.Fatalf("decode: %#v, %v", got, err)
		}
		if _, err := decodeRegistryVersions(want, "foreign"); err == nil {
			t.Fatal("accepted cross-repository metadata")
		}
	})
	t.Run("invalid", func(t *testing.T) {
		for _, raw := range [][]byte{{0x00}, {0x0a, 0x10, 0x01}, {0x08, 0x80}} {
			if _, err := decodeRegistryVersions(raw, "local"); err == nil {
				t.Fatalf("decoded malformed protobuf: %x", raw)
			}
		}
	})
}

func TestHexRegistryGroup(t *testing.T) {
	d := New()
	localKey := fixtureRegistryKey(t)
	upstreamKey := fixtureRegistryKey(t)
	keyFile := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(localKey)}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARKA_HEX_SIGNING_KEY_FILE", keyFile)
	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "local", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy,
		Upstream: &domain.UpstreamConfig{URL: "https://example.invalid/repository/remote"}}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "aggregate", Type: domain.RepoTypeGroup}

	archive, inner := hexReleaseFixture(t, "demo", "1.0.0")
	remoteArchive, remoteInner := hexReleaseFixture(t, "demo", "2.0.0")
	remoteOuter := sha256.Sum256(remoteArchive)
	mirrored := func(version string) registryRelease {
		fields := appendWireString(nil, 1, version)
		fields = appendWireBytes(fields, 2, remoteInner[:])
		fields = appendWireBytes(fields, 5, remoteOuter[:])
		return registryRelease{version: version, fields: fields}
	}
	remoteRelease := mirrored("2.0.0")
	advisory := appendWireString(nil, 1, "CVE-2026-0001")
	remoteRelease.advisories = [][]byte{advisory}
	rt := &testRuntime{
		assets: map[domain.RepoID]map[string]testAsset{}, members: []domain.Repository{hosted, proxy},
		proxyOptions: map[string]spi.ProxyCacheOptions{},
		upstream: map[string][]byte{
			"public_key": pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&upstreamKey.PublicKey)}),
			"versions": fixtureSignRegistry(t, upstreamKey, encodeRegistryIndex("remote", "versions",
				registryIndex{"demo": {"1.0.0": versionRetired, "2.0.0": versionAdvisory}})),
			"packages/demo": fixtureSignRegistry(t, upstreamKey, encodeRegistryPackage("remote", "demo", []registryRelease{
				mirrored("1.0.0"), remoteRelease,
			})),
			"tarballs/demo-2.0.0.tar": remoteArchive,
		},
	}
	request := func(repo domain.Repository, method, path string, body []byte, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		d.Serve(w, httptest.NewRequest(method, "/"+path, bytes.NewReader(body)),
			spi.ProtocolRequest{Repository: repo, RelPath: path}, rt)
		if w.Code != status {
			t.Fatalf("%s %s/%s: %d, want %d: %s", method, repo.Name, path, w.Code, status, w.Body)
		}
		return w.Body.Bytes()
	}
	unpack := func(raw []byte) []byte {
		t.Helper()
		payload, err := verifyRegistry(raw, &localKey.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		return payload
	}
	for _, path := range []string{"names", "versions", "packages/demo", "public_key", "api/packages/demo/releases", "tarballs/demo-2.0.0.tar"} {
		if got, _, err := d.ParsePath(path); err != nil || got != path {
			t.Fatalf("parse %q: %q %v", path, got, err)
		}
	}

	request(hosted, http.MethodPost, "api/packages/other/releases", archive, http.StatusBadRequest)
	request(hosted, http.MethodPost, "api/packages/demo/releases", archive, http.StatusCreated)
	request(hosted, http.MethodPut, "tarballs/demo-1.0.0.tar", archive, http.StatusCreated)
	publicRaw := request(group, http.MethodGet, "public_key", nil, http.StatusOK)
	public, err := parseRegistryPublicKey(publicRaw)
	if err != nil || !public.Equal(&localKey.PublicKey) {
		t.Fatal("public_key differs from registry signing key")
	}

	// Check package metadata is re-signed and the Hosted checksum wins the duplicate.
	res := request(group, http.MethodGet, "packages/demo", nil, http.StatusOK)
	releases, err := decodeRegistryPackage(unpack(res), "aggregate", "demo")
	if err != nil || len(releases) != 2 || releases[0].version != "1.0.0" || releases[1].version != "2.0.0" {
		t.Fatalf("package decode: %+v, %v", releases, err)
	}
	localOuter := sha256.Sum256(archive)
	var dependency []byte
	for f, err := range wireFields(releases[0].fields) {
		if err != nil {
			t.Fatal(err)
		}
		switch f.number {
		case 2:
			if !bytes.Equal(f.bytes, inner[:]) {
				t.Fatalf("inner checksum: %x", f.bytes)
			}
		case 3:
			dependency = f.bytes
		case 5:
			if !bytes.Equal(f.bytes, localOuter[:]) {
				t.Fatalf("outer checksum: %x", f.bytes)
			}
		}
	}
	wantDep, _ := hex.DecodeString("0a076578616d706c6512067e3e20312e301801")
	if !bytes.Equal(dependency, wantDep) || !reflect.DeepEqual(releases[1].advisories, [][]byte{advisory}) {
		t.Fatal("lost dependency or advisory metadata")
	}
	if _, err := verifyRegistry(res, &upstreamKey.PublicKey); err == nil {
		t.Fatal("merged registry signature verified under the upstream key")
	}
	if !bytes.Equal(request(group, http.MethodGet, "tarballs/demo-1.0.0.tar", nil, http.StatusOK), archive) ||
		!bytes.Equal(request(group, http.MethodGet, "tarballs/demo-2.0.0.tar", nil, http.StatusOK), remoteArchive) {
		t.Fatal("download bytes differ from the selected members")
	}
	names := unpack(request(group, http.MethodGet, "names", nil, http.StatusOK))
	if !bytes.Equal(names, encodeRegistryIndex("aggregate", "names", registryIndex{"demo": nil})) {
		t.Fatalf("names payload: %x", names)
	}
	versions := unpack(request(group, http.MethodGet, "versions", nil, http.StatusOK))
	got, err := decodeRegistryVersions(versions, "aggregate")
	want := registryIndex{"demo": {"1.0.0": 0, "2.0.0": versionAdvisory}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("versions: %+v, %v", got, err)
	}
	// Packages created before the binary protocol have no stored inner checksum.
	a := rt.assets[hosted.ID][storedPath+".json"]
	a.body = []byte(`{"name":"demo"}`)
	rt.assets[hosted.ID][storedPath+".json"] = a
	request(hosted, http.MethodGet, "packages/demo", nil, http.StatusOK)
	if body := request(hosted, http.MethodGet, "api/packages/demo", nil, http.StatusOK); strings.Contains(string(body), innerChecksumField) {
		t.Fatal("internal checksum leaked into the JSON API")
	}
	rt.quarantined = hosted.ID
	got, err = decodeRegistryVersions(unpack(request(group, http.MethodGet, "versions", nil, http.StatusOK)), "aggregate")
	if err != nil || !reflect.DeepEqual(got, registryIndex{"demo": {"2.0.0": versionAdvisory}}) {
		t.Fatalf("quarantined package version leaked: %+v, %v", got, err)
	}
	rt.upstream["packages/demo"] = fixtureSignRegistry(t, localKey, encodeRegistryPackage("remote", "demo", []registryRelease{remoteRelease}))
	request(proxy, http.MethodGet, "packages/demo", nil, http.StatusBadGateway)
}

func fixtureRegistryKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func fixtureSignRegistry(t *testing.T, key *rsa.PrivateKey, payload []byte) []byte {
	t.Helper()
	data, err := signRegistry(payload, key)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func hexReleaseFixture(t *testing.T, name, version string) ([]byte, [sha256.Size]byte) {
	t.Helper()
	meta := `{<<"name">>,<<"` + name + `">>}.
{<<"version">>,<<"` + version + `">>}.
{<<"requirements">>,[{<<"example">>,[{<<"requirement">>,<<"~> 1.0">>},{<<"optional">>,true}]}]}.
`
	contents := string(tgzFixture(t, "mix.exs", version))
	inner := sha256.Sum256([]byte("3" + meta + contents))
	var data bytes.Buffer
	writeTar(t, &data, [2]string{"VERSION", "3"}, [2]string{"CHECKSUM", strings.ToUpper(hex.EncodeToString(inner[:]))},
		[2]string{"metadata.config", meta}, [2]string{"contents.tar.gz", contents})
	return data.Bytes(), inner
}
