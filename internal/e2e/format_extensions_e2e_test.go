package e2e

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/signing"
	"github.com/ccsert/arka/pkg/api"
	"github.com/google/uuid"
)

func TestLiveFormatExtensions(t *testing.T) {
	f := newOperationsFixture(t)
	t.Run("APT refresh key rotation and reindex", f.testAPTSignatureRefresh)
	t.Run("RPM separate depth two indices", f.testRPMRepodataDepth)
	t.Run("OHPM signatures publish scopes and replica replay protection", f.testOHPMSignedLogin)
}

func (f operationsFixture) exchange(t *testing.T, base, method, target, authorization string, headers http.Header, body []byte) (int, http.Header, []byte) {
	t.Helper()
	r, err := http.NewRequestWithContext(f.ctx, method, base+target, bytes.NewReader(body))
	mustOperations(t, err)
	if headers != nil {
		r.Header = headers.Clone()
	}
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	w, err := http.DefaultClient.Do(r)
	mustOperations(t, err)
	defer w.Body.Close()
	raw, err := io.ReadAll(w.Body)
	mustOperations(t, err)
	return w.StatusCode, w.Header, raw
}

func (f operationsFixture) formatGet(t *testing.T, path string, status int) (http.Header, []byte) {
	t.Helper()
	got, headers, body := f.exchange(t, f.auth.BaseURL, "GET", path, "Bearer "+f.auth.Token, nil, nil)
	if got != status {
		t.Fatalf("%s: status %d want %d, body %s", path, got, status, body)
	}
	return headers, body
}

func (f operationsFixture) reindex(t *testing.T, id string) {
	t.Helper()
	admin, err := f.db.GetUserByUsername(f.ctx, "admin")
	mustOperations(t, err)
	repo, err := domain.ParseRepoID(id)
	mustOperations(t, err)
	result, err := f.kernel.ReindexRepository(f.ctx, domain.Principal{UserID: admin.ID, Role: admin.Role, Authenticated: true}, repo)
	mustOperations(t, err)
	if result.MetadataUpdated == 0 {
		t.Fatal("reindex did not publish metadata")
	}
}

func (f operationsFixture) testAPTSignatureRefresh(t *testing.T) {
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{
		Name: "apt-refresh", Type: "hosted", Format: "apt",
		FormatConfig: &api.RepositoryFormatConfig{APTSignatureRefreshSeconds: new(60), APTSignatureValiditySeconds: new(180),
			Distributions: new([]string{"stable"})},
	})
	mustOperations(t, err)
	if repo.FormatConfig == nil || *repo.FormatConfig.APTSignatureRefreshSeconds != 60 {
		t.Fatalf("wrong APT API config: %+v", repo.FormatConfig)
	}
	_, err = f.auth.UpdateRepository(f.ctx, repo.ID, api.UpdateRepositoryRequest{
		FormatConfig: &api.RepositoryFormatConfig{APTSignatureValiditySeconds: new(240)},
	})
	mustOperations(t, err)
	cfg, err := f.auth.GetRepository(f.ctx, repo.ID)
	mustOperations(t, err)
	if cfg.FormatConfig == nil || *cfg.FormatConfig.APTSignatureRefreshSeconds != 60 || (*cfg.FormatConfig.Distributions)[0] != "stable" {
		t.Fatal("partial APT settings update lost existing configuration")
	}
	mustOperations(t, f.auth.UploadAsset(f.ctx, repo.Name, "test_1.0.0_amd64.deb", bytes.NewReader(buildDebFixture(t, "test", "1.0.0", "amd64")), ""))
	generate := func(name string, staged bool) api.SigningKey {
		key, err := f.auth.GenerateSigningKey(f.ctx, api.GenerateSigningKeyRequest{Name: name, Algorithm: "rsa-2048", RepoID: repo.ID, Staged: staged})
		mustOperations(t, err)
		return key
	}
	base := "/repository/" + repo.Name + "/"
	prefix := base + "dists/stable/"
	generate("first", false)
	first, oldSigned := f.formatGet(t, prefix+"InRelease", 200)
	_, oldKey := f.formatGet(t, base+"key.gpg", 200)
	mustOperations(t, signing.VerifyClearsign(oldKey, oldSigned))
	if first.Get("X-Arka-APT-Signed-At") == "" || first.Get("X-Arka-APT-Valid-Until") == "" || !bytes.Contains(oldSigned, []byte("Valid-Until: ")) {
		t.Fatal("APT signing status and expiry were omitted")
	}
	staged := generate("rotated", true)
	if staged.Enabled || staged.PublicKeyArmored == "" {
		t.Fatal("new APT key must be available for trust distribution before activation")
	}
	_, stillActive := f.formatGet(t, base+"key.gpg", 200)
	if !bytes.Equal(stillActive, oldKey) {
		t.Fatal("staging changed the serving key")
	}
	active, err := f.auth.ActivateSigningKey(f.ctx, staged.ID)
	mustOperations(t, err)
	if !active.Enabled || active.Fingerprint != staged.Fingerprint {
		t.Fatal("atomic activation did not switch to the staged key")
	}
	conditional := http.Header{"If-None-Match": []string{first.Get("ETag")}}
	status, second, clear := f.exchange(t, f.auth.BaseURL, "GET", prefix+"InRelease", "Bearer "+f.auth.Token, conditional, nil)
	if status != 200 || second.Get("ETag") == first.Get("ETag") {
		t.Fatalf("key rotation served a stale signature: %d", status)
	}
	_, key := f.formatGet(t, base+"key.gpg", 200)
	_, release := f.formatGet(t, prefix+"Release", 200)
	_, detached := f.formatGet(t, prefix+"Release.gpg", 200)
	mustOperations(t, signing.VerifyClearsign(key, clear))
	mustOperations(t, signing.VerifyDetachedASCII(key, detached, release))
	if signing.VerifyClearsign(oldKey, clear) == nil {
		t.Fatal("old APT public key still validates the rotated signature")
	}
	f.reindex(t, repo.ID)
	rid, err := domain.ParseRepoID(repo.ID)
	mustOperations(t, err)
	for _, p := range []string{"Release", "InRelease", "Release.gpg"} {
		_, err := f.db.GetAssetByPath(f.ctx, rid, "dists/stable/"+p)
		mustOperations(t, err)
	}
}

func (f operationsFixture) testRPMRepodataDepth(t *testing.T) {
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "rpm-depth", Type: "hosted", Format: "rpm",
		FormatConfig: &api.RepositoryFormatConfig{RepodataDepth: new(2)}})
	mustOperations(t, err)
	base := "/repository/" + repo.Name + "/"
	pkgA := "el9/x86_64/packages/pkg-x-1.0.0-1.x86_64.rpm"
	pkgB := "el8/aarch64/packages/pkg-arm-1.0.0-1.aarch64.rpm"
	mustOperations(t, f.auth.UploadAsset(f.ctx, repo.Name, pkgA, bytes.NewReader(buildRPMFixture("pkg-x", "1.0.0", "1", "x86_64")), ""))
	prefixA, prefixB := "el9/x86_64/", "el8/aarch64/"
	old, _ := f.formatGet(t, base+prefixA+"repodata/repomd.xml", 200)
	mustOperations(t, f.auth.UploadAsset(f.ctx, repo.Name, pkgB, bytes.NewReader(buildRPMFixture("pkg-arm", "1.0.0", "1", "aarch64")), ""))
	current, _ := f.formatGet(t, base+prefixA+"repodata/repomd.xml", 200)
	if old.Get("ETag") != current.Get("ETag") {
		t.Fatal("writing another RPM subtree changed the first manifest")
	}
	f.reindex(t, repo.ID)
	f.formatGet(t, base+"repodata/repomd.xml", 404)
	for _, tc := range []struct{ prefix, pkg, allowed, excluded string }{
		{prefixA, pkgA, "pkg-x", "pkg-arm"}, {prefixB, pkgB, "pkg-arm", "pkg-x"},
	} {
		_, raw := f.formatGet(t, base+tc.prefix+"repodata/repomd.xml", 200)
		var md struct {
			Data []struct {
				Kind     string `xml:"type,attr"`
				Location struct {
					Href string `xml:"href,attr"`
				} `xml:"location"`
			} `xml:"data"`
		}
		mustOperations(t, xml.Unmarshal(raw, &md))
		if len(md.Data) != 3 {
			t.Fatalf("incomplete RPM metadata: %s", raw)
		}
		for _, item := range md.Data {
			_, canonical := f.formatGet(t, base+tc.prefix+item.Location.Href, 200)
			_, alias := f.formatGet(t, base+tc.prefix+"repodata/"+item.Kind+".xml.gz", 200)
			if !bytes.Equal(alias, canonical) {
				t.Fatal("RPM metadata alias and hashed bytes diverged")
			}
			r, err := gzip.NewReader(bytes.NewReader(canonical))
			mustOperations(t, err)
			xml, err := io.ReadAll(r)
			mustOperations(t, err)
			mustOperations(t, r.Close())
			if !bytes.Contains(xml, []byte(tc.allowed)) || bytes.Contains(xml, []byte(tc.excluded)) ||
				item.Kind == "primary" && !bytes.Contains(xml, []byte(strings.TrimPrefix(tc.pkg, tc.prefix))) {
				t.Fatalf("wrong %s index for %s: %s", item.Kind, tc.prefix, xml)
			}
		}
		f.formatGet(t, base+tc.pkg, 200)
	}
}

func (f operationsFixture) testOHPMSignedLogin(t *testing.T) {
	writer, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{Username: "ohpm-writer", Role: "member", Password: "fixture-publisher-password"})
	mustOperations(t, err)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	mustOperations(t, err)
	pub := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&key.PublicKey)})
	cfg := &api.RepositoryFormatConfig{OHPMPublishKeys: new([]api.RepositoryPublishKey{{PublishID: "ARKA-TEST", UserID: writer.ID, PublicKey: string(pub)}})}
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "ohpm-auth", Type: "hosted", Format: "ohpm", FormatConfig: cfg})
	mustOperations(t, err)
	if repo.FormatConfig == nil || repo.FormatConfig.OHPMPublishKeys == nil || len(*repo.FormatConfig.OHPMPublishKeys) != 1 {
		t.Fatal("OHPM key binding was not returned at creation")
	}
	other, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "ohpm-second", Type: "hosted", Format: "ohpm", FormatConfig: cfg})
	mustOperations(t, err)
	for _, id := range []string{repo.ID, other.ID} {
		_, err := f.auth.UpsertRepositoryGrant(f.ctx, id, api.UpsertGrantRequest{UserID: writer.ID, Permission: "write", PathPrefix: "arkalive"})
		mustOperations(t, err)
	}
	makeProof := func(now time.Time) []byte {
		t.Helper()
		nonce := strings.ReplaceAll(uuid.NewString(), "-", "")
		stamp := now.UnixMilli()
		digest := sha256.Sum256(fmt.Appendf(nil, "v1-ARKA-TEST-%d-%s", stamp, nonce))
		sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
		mustOperations(t, err)
		raw, err := json.Marshal(struct {
			PublishID string `json:"publishId"`
			Timestamp int64  `json:"timestamp"`
			Nonce     string `json:"nonce"`
			Signature string `json:"signature"`
			Version   string `json:"version"`
		}{"ARKA-TEST", stamp, nonce, base64.StdEncoding.EncodeToString(sig), "v1"})
		mustOperations(t, err)
		return raw
	}
	const firstPath = "/repository/ohpm-auth/"
	loginHeaders := http.Header{"Command": []string{"login"}, "Version": []string{"v1"}, "Content-Type": []string{"application/json"}}
	expired, _, _ := f.exchange(t, f.auth.BaseURL, "POST", firstPath+"login", "", loginHeaders, makeProof(time.Now().Add(-6*time.Minute)))
	if expired != 401 {
		t.Fatalf("expired proof accepted: %d", expired)
	}
	peer := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.peerKernel}).Handler())
	defer peer.Close()
	proof := makeProof(time.Now())
	var tampered struct {
		PublishID string `json:"publishId"`
		Timestamp int64  `json:"timestamp"`
		Nonce     string `json:"nonce"`
		Signature string `json:"signature"`
		Version   string `json:"version"`
	}
	mustOperations(t, json.Unmarshal(proof, &tampered))
	tampered.Timestamp++
	invalidProof, err := json.Marshal(tampered)
	mustOperations(t, err)
	if status, _, _ := f.exchange(t, f.auth.BaseURL, "POST", firstPath+"login", "", loginHeaders, invalidProof); status != 401 {
		t.Fatalf("altered signature transcript was accepted: %d", status)
	}
	type result struct {
		status  int
		headers http.Header
		body    []byte
	}
	resultCh := make(chan result, 2)
	var wg sync.WaitGroup
	for _, url := range []string{f.auth.BaseURL, peer.URL} {
		wg.Go(func() {
			status, header, raw := f.exchange(t, url, "POST", firstPath+"login", "", loginHeaders, proof)
			resultCh <- result{status, header, raw}
		})
	}
	wg.Wait()
	close(resultCh)
	var token string
	var denied int
	for r := range resultCh {
		switch r.status {
		case 200:
			var data struct{ Token string }
			mustOperations(t, json.Unmarshal(r.body, &data))
			token = data.Token
			if r.headers.Get("Cache-Control") != "no-store" {
				t.Fatal("login response is cacheable")
			}
		case 401:
			denied++
		default:
			t.Fatalf("unexpected signed login status: %d: %s", r.status, r.body)
		}
	}
	if token == "" || denied != 1 {
		t.Fatal("signed proof must succeed exactly once across replicas")
	}
	if status, _, _ := f.exchange(t, f.auth.BaseURL, "POST", "/repository/ohpm-second/login", "", loginHeaders, proof); status != 401 {
		t.Fatalf("signed proof replayed against another repository: %d", status)
	}
	har := migrationTarGzip(t, "package/oh-package.json5", `{"name":"arkalive","version":"1.0.0","main":"Index.ets"}`)
	payload, err := json.Marshal(struct {
		Name        string          `json:"name"`
		Versions    json.RawMessage `json:"versions"`
		Attachments map[string]struct {
			Data []byte `json:"data"`
		} `json:"_attachments"`
	}{
		Name: "arkalive", Versions: json.RawMessage(`{"1.0.0":{"dist":{"tarball":"https://registry.example/arkalive/-/arkalive-1.0.0.har"}}}`),
		Attachments: map[string]struct {
			Data []byte `json:"data"`
		}{"arkalive-1.0.0.har": {har}},
	})
	mustOperations(t, err)
	for _, tc := range []struct {
		method, path, auth string
		status             int
	}{
		{"GET", "/api/v1/repositories", "Bearer " + token, 401},
		{"GET", firstPath + "arkalive", token, 401},
		{"PUT", "/repository/ohpm-second/arkalive", token, 403},
		{"PUT", firstPath + "unauthorized", token, 403},
		{"PUT", firstPath + "arkalive", token, 201},
	} {
		got, _, body := f.exchange(t, f.auth.BaseURL, tc.method, tc.path, tc.auth, nil, payload)
		if got != tc.status {
			t.Fatalf("%s %s returned %d, want %d: %s", tc.method, tc.path, got, tc.status, body)
		}
	}
	headers, manifest := f.formatGet(t, firstPath+"arkalive", 200)
	if headers.Get("Package-Type") != "ohpm" || !bytes.Contains(manifest, []byte("arkalive-1.0.0.har")) {
		t.Fatal("published OHPM version is absent from native packument")
	}
	_, raw := f.formatGet(t, firstPath+"arkalive/-/arkalive-1.0.0.har", 200)
	if !bytes.Equal(raw, har) {
		t.Fatal("published OHPM archive did not round-trip")
	}
}
