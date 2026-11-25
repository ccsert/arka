package oci

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type storedObject struct {
	asset domain.Asset
	coord *spi.Coordinate
	data  []byte
}

type mockRuntime struct {
	mu       sync.RWMutex
	assets   map[domain.RepoID]map[string]storedObject
	groupMap map[domain.RepoID][]domain.Repository
	upstream map[string]func() (*spi.UpstreamResponse, error)
}

func newMockRuntime() *mockRuntime {
	return &mockRuntime{
		assets:   make(map[domain.RepoID]map[string]storedObject),
		groupMap: make(map[domain.RepoID][]domain.Repository),
		upstream: make(map[string]func() (*spi.UpstreamResponse, error)),
	}
}

func (m *mockRuntime) PutAsset(_ context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	s256 := sha256.Sum256(data)
	s1 := sha1.Sum(data)
	sm := md5.Sum(data)
	hex256 := hex.EncodeToString(s256[:])
	hex1 := hex.EncodeToString(s1[:])
	hexM := hex.EncodeToString(sm[:])

	if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, hex256) {
		return domain.Asset{}, domain.ChecksumMismatch("sha256 mismatch")
	}

	asset := domain.Asset{
		ID:          domain.NewAssetID(),
		RepoID:      req.Repository.ID,
		Path:        req.RelPath,
		ContentType: req.ContentType,
		SizeBytes:   int64(len(data)),
		SHA256:      hex256,
		SHA1:        hex1,
		MD5:         hexM,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.assets[req.Repository.ID] == nil {
		m.assets[req.Repository.ID] = make(map[string]storedObject)
	}
	m.assets[req.Repository.ID][req.RelPath] = storedObject{asset: asset, coord: req.Coordinate, data: data}
	return asset, nil
}

func (m *mockRuntime) GetAsset(_ context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.assets[repo.ID][relPath]
	if !ok {
		return domain.Asset{}, nil, domain.NotFound("not found")
	}
	return obj.asset, io.NopCloser(bytes.NewReader(obj.data)), nil
}

func (m *mockRuntime) HeadAsset(_ context.Context, repo domain.Repository, relPath string) (domain.Asset, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.assets[repo.ID][relPath]
	if !ok {
		return domain.Asset{}, domain.NotFound("not found")
	}
	return obj.asset, nil
}

func (m *mockRuntime) DeleteAsset(_ context.Context, repo domain.Repository, relPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.assets[repo.ID], relPath)
	return nil
}

func (m *mockRuntime) ListAssets(_ context.Context, repoID domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Asset
	for p, obj := range m.assets[repoID] {
		if strings.HasPrefix(p, prefix) {
			out = append(out, obj.asset)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (m *mockRuntime) ResolveGroupMembers(_ context.Context, group domain.Repository, _ domain.Principal) ([]domain.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.groupMap[group.ID], nil
}

func (m *mockRuntime) FetchUpstream(_ context.Context, _ domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	m.mu.RLock()
	fn, ok := m.upstream[relPath]
	m.mu.RUnlock()
	if !ok {
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return fn()
}

func (m *mockRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return nil
}

func (m *mockRuntime) PublishEvent(_ context.Context, _ spi.Event) {}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestVersionCheckBothMounts(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "docker-hosted", Format: "oci", Type: domain.RepoTypeHosted}

	// Via Serve (/repository/{repo}/v2/)
	req1 := httptest.NewRequest(http.MethodGet, "/repository/docker-hosted/v2/", nil)
	rec1 := httptest.NewRecorder()
	d.Serve(rec1, req1, spi.ProtocolRequest{Repository: repo, RelPath: "v2/", BaseURL: "https://registry.local"}, rt)
	if rec1.Code != http.StatusOK || rec1.Header().Get("Docker-Distribution-Api-Version") != "registry/2.0" {
		t.Fatalf("Serve /v2/ failed: status=%d header=%q", rec1.Code, rec1.Header().Get("Docker-Distribution-Api-Version"))
	}

	// Via ServeV2 (/v2/{repo}/)
	req2 := httptest.NewRequest(http.MethodGet, "/v2/docker-hosted/", nil)
	rec2 := httptest.NewRecorder()
	d.ServeV2(rec2, req2, repo, "", domain.Principal{}, "https://registry.local", rt)
	if rec2.Code != http.StatusOK || rec2.Header().Get("Docker-Distribution-Api-Version") != "registry/2.0" {
		t.Fatalf("ServeV2 /v2/ failed: status=%d header=%q", rec2.Code, rec2.Header().Get("Docker-Distribution-Api-Version"))
	}
}

func TestChunkedAndMonolithicBlobUploadAndRead(t *testing.T) {
	d := New()
	d.spoolDir = t.TempDir()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "oci-hosted", Format: "oci", Type: domain.RepoTypeHosted}

	// 1. Chunked upload: POST -> PATCH -> PATCH -> PUT?digest=sha256:...
	part1 := []byte("layer-chunk-one-")
	part2 := []byte("layer-chunk-two-")
	part3 := []byte("final-bytes")
	fullBlob := append(append(append([]byte{}, part1...), part2...), part3...)
	fullHex := sha256Hex(fullBlob)

	startReq := httptest.NewRequest(http.MethodPost, "/v2/oci-hosted/org/app/blobs/uploads/", nil)
	startRec := httptest.NewRecorder()
	d.ServeV2(startRec, startReq, repo, "org/app/blobs/uploads/", domain.Principal{}, "https://reg.local", rt)
	if startRec.Code != http.StatusAccepted {
		t.Fatalf("start upload failed: %d %s", startRec.Code, startRec.Body.String())
	}
	uid := startRec.Header().Get("Docker-Upload-UUID")
	if uid == "" {
		t.Fatal("missing Docker-Upload-UUID")
	}

	// Remember spool file path to verify cleanup after PUT.
	sess := d.getSession(uid, repo.ID)
	if sess == nil {
		t.Fatal("expected active upload session")
	}
	spoolFile := sess.filePath

	// PATCH 1
	p1Req := httptest.NewRequest(http.MethodPatch, "/v2/oci-hosted/org/app/blobs/uploads/"+uid, bytes.NewReader(part1))
	p1Rec := httptest.NewRecorder()
	d.ServeV2(p1Rec, p1Req, repo, "org/app/blobs/uploads/"+uid, domain.Principal{}, "https://reg.local", rt)
	if p1Rec.Code != http.StatusAccepted || p1Rec.Header().Get("Range") != fmt.Sprintf("0-%d", len(part1)-1) {
		t.Fatalf("patch 1 failed: %d range=%q", p1Rec.Code, p1Rec.Header().Get("Range"))
	}

	// PATCH 2
	p2Req := httptest.NewRequest(http.MethodPatch, "/v2/oci-hosted/org/app/blobs/uploads/"+uid, bytes.NewReader(part2))
	p2Rec := httptest.NewRecorder()
	d.ServeV2(p2Rec, p2Req, repo, "org/app/blobs/uploads/"+uid, domain.Principal{}, "https://reg.local", rt)
	if p2Rec.Code != http.StatusAccepted {
		t.Fatalf("patch 2 failed: %d", p2Rec.Code)
	}

	// PUT complete with trailing bytes
	putReq := httptest.NewRequest(http.MethodPut, "/v2/oci-hosted/org/app/blobs/uploads/"+uid+"?digest=sha256:"+fullHex, bytes.NewReader(part3))
	putRec := httptest.NewRecorder()
	d.ServeV2(putRec, putReq, repo, "org/app/blobs/uploads/"+uid, domain.Principal{}, "https://reg.local", rt)
	if putRec.Code != http.StatusCreated {
		t.Fatalf("put complete failed: %d %s", putRec.Code, putRec.Body.String())
	}
	if putRec.Header().Get("Docker-Content-Digest") != "sha256:"+fullHex {
		t.Fatalf("unexpected digest header: %q", putRec.Header().Get("Docker-Content-Digest"))
	}

	// Verify temp spool cleaned up and session removed.
	if _, err := os.Stat(spoolFile); !os.IsNotExist(err) {
		t.Fatalf("expected temp spool file %s to be deleted", spoolFile)
	}
	if d.getSession(uid, repo.ID) != nil {
		t.Fatal("expected upload session to be removed")
	}

	// HEAD & GET blob
	headReq := httptest.NewRequest(http.MethodHead, "/v2/oci-hosted/org/app/blobs/sha256:"+fullHex, nil)
	headRec := httptest.NewRecorder()
	d.ServeV2(headRec, headReq, repo, "org/app/blobs/sha256:"+fullHex, domain.Principal{}, "https://reg.local", rt)
	if headRec.Code != http.StatusOK || headRec.Header().Get("Docker-Content-Digest") != "sha256:"+fullHex || headRec.Header().Get("Content-Length") != fmt.Sprintf("%d", len(fullBlob)) {
		t.Fatalf("HEAD blob failed: status=%d digest=%q len=%q", headRec.Code, headRec.Header().Get("Docker-Content-Digest"), headRec.Header().Get("Content-Length"))
	}

	getReq := httptest.NewRequest(http.MethodGet, "/v2/oci-hosted/org/app/blobs/sha256:"+fullHex, nil)
	getRec := httptest.NewRecorder()
	d.ServeV2(getRec, getReq, repo, "org/app/blobs/sha256:"+fullHex, domain.Principal{}, "https://reg.local", rt)
	if getRec.Code != http.StatusOK || !bytes.Equal(getRec.Body.Bytes(), fullBlob) {
		t.Fatalf("GET blob failed: status=%d body=%q", getRec.Code, getRec.Body.String())
	}

	// 2. Monolithic upload + digest mismatch check
	monoBytes := []byte("monolithic-config-json")
	monoHex := sha256Hex(monoBytes)

	badMonoReq := httptest.NewRequest(http.MethodPost, "/v2/oci-hosted/org/app/blobs/uploads/?digest=sha256:"+strings.Repeat("0", 64), bytes.NewReader(monoBytes))
	badMonoRec := httptest.NewRecorder()
	d.ServeV2(badMonoRec, badMonoReq, repo, "org/app/blobs/uploads/", domain.Principal{}, "https://reg.local", rt)
	if badMonoRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad monolithic digest, got %d", badMonoRec.Code)
	}

	goodMonoReq := httptest.NewRequest(http.MethodPost, "/v2/oci-hosted/org/app/blobs/uploads/?digest=sha256:"+monoHex, bytes.NewReader(monoBytes))
	goodMonoRec := httptest.NewRecorder()
	d.ServeV2(goodMonoRec, goodMonoReq, repo, "org/app/blobs/uploads/", domain.Principal{}, "https://reg.local", rt)
	if goodMonoRec.Code != http.StatusCreated || goodMonoRec.Header().Get("Docker-Content-Digest") != "sha256:"+monoHex {
		t.Fatalf("monolithic upload failed: %d %s", goodMonoRec.Code, goodMonoRec.Body.String())
	}
}

func TestManifestPutGetHeadAndTagsList(t *testing.T) {
	d := New()
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "oci-hosted", Format: "oci", Type: domain.RepoTypeHosted}

	manifestBody := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","layers":[]}`)
	manifestHex := sha256Hex(manifestBody)
	mediaType := "application/vnd.oci.image.manifest.v1+json"

	// PUT by tag v1.0.0 via Nexus-compatible /repository/{repo}/v2/...
	putReq := httptest.NewRequest(http.MethodPut, "/repository/oci-hosted/v2/team/service/manifests/v1.0.0", bytes.NewReader(manifestBody))
	putReq.Header.Set("Content-Type", mediaType)
	putRec := httptest.NewRecorder()
	d.Serve(putRec, putReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "v2/team/service/manifests/v1.0.0",
		BaseURL:    "https://arka.local",
	}, rt)
	if putRec.Code != http.StatusCreated {
		t.Fatalf("manifest PUT failed: %d %s", putRec.Code, putRec.Body.String())
	}
	if putRec.Header().Get("Docker-Content-Digest") != "sha256:"+manifestHex {
		t.Fatalf("unexpected Docker-Content-Digest: %q", putRec.Header().Get("Docker-Content-Digest"))
	}

	// Verify both digest and tag assets exist with expected coordinate.
	if _, ok := rt.assets[repo.ID]["manifests/sha256/"+manifestHex]; !ok {
		t.Fatal("expected digest manifest asset")
	}
	tagObj, ok := rt.assets[repo.ID]["manifests/tags/team/service/v1.0.0"]
	if !ok {
		t.Fatal("expected tag manifest asset")
	}
	if tagObj.coord == nil || tagObj.coord.Namespace != "team/service" || tagObj.coord.Name != "team/service" || tagObj.coord.Version != "v1.0.0" {
		t.Fatalf("unexpected tag coordinate: %+v", tagObj.coord)
	}

	// Also push tag latest.
	putReq2 := httptest.NewRequest(http.MethodPut, "/v2/oci-hosted/team/service/manifests/latest", bytes.NewReader(manifestBody))
	putReq2.Header.Set("Content-Type", mediaType)
	putRec2 := httptest.NewRecorder()
	d.ServeV2(putRec2, putReq2, repo, "team/service/manifests/latest", domain.Principal{}, "https://arka.local", rt)
	if putRec2.Code != http.StatusCreated {
		t.Fatalf("manifest PUT latest failed: %d", putRec2.Code)
	}

	// GET by tag & HEAD by digest preserve Content-Type and Docker-Content-Digest.
	getTagReq := httptest.NewRequest(http.MethodGet, "/v2/oci-hosted/team/service/manifests/v1.0.0", nil)
	getTagRec := httptest.NewRecorder()
	d.ServeV2(getTagRec, getTagReq, repo, "team/service/manifests/v1.0.0", domain.Principal{}, "https://arka.local", rt)
	if getTagRec.Code != http.StatusOK || getTagRec.Header().Get("Content-Type") != mediaType || getTagRec.Header().Get("Docker-Content-Digest") != "sha256:"+manifestHex || !bytes.Equal(getTagRec.Body.Bytes(), manifestBody) {
		t.Fatalf("GET manifest by tag mismatch: status=%d ct=%q digest=%q", getTagRec.Code, getTagRec.Header().Get("Content-Type"), getTagRec.Header().Get("Docker-Content-Digest"))
	}

	headDigReq := httptest.NewRequest(http.MethodHead, "/v2/oci-hosted/team/service/manifests/sha256:"+manifestHex, nil)
	headDigRec := httptest.NewRecorder()
	d.ServeV2(headDigRec, headDigReq, repo, "team/service/manifests/sha256:"+manifestHex, domain.Principal{}, "https://arka.local", rt)
	if headDigRec.Code != http.StatusOK || headDigRec.Header().Get("Content-Type") != mediaType || headDigRec.Header().Get("Docker-Content-Digest") != "sha256:"+manifestHex {
		t.Fatalf("HEAD manifest by digest mismatch: status=%d ct=%q", headDigRec.Code, headDigRec.Header().Get("Content-Type"))
	}

	// PUT by mismatched digest rejected with 400.
	badDigReq := httptest.NewRequest(http.MethodPut, "/v2/oci-hosted/team/service/manifests/sha256:"+strings.Repeat("a", 64), bytes.NewReader(manifestBody))
	badDigRec := httptest.NewRecorder()
	d.ServeV2(badDigRec, badDigReq, repo, "team/service/manifests/sha256:"+strings.Repeat("a", 64), domain.Principal{}, "https://arka.local", rt)
	if badDigRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on manifest digest mismatch, got %d", badDigRec.Code)
	}

	// GET tags/list returns sorted tags.
	tagsReq := httptest.NewRequest(http.MethodGet, "/v2/oci-hosted/team/service/tags/list", nil)
	tagsRec := httptest.NewRecorder()
	d.ServeV2(tagsRec, tagsReq, repo, "team/service/tags/list", domain.Principal{}, "https://arka.local", rt)
	if tagsRec.Code != http.StatusOK {
		t.Fatalf("tags/list failed: %d %s", tagsRec.Code, tagsRec.Body.String())
	}
	var tagsResp struct {
		Name string   `json:"name"`
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(tagsRec.Body.Bytes(), &tagsResp); err != nil {
		t.Fatalf("unmarshal tags/list: %v", err)
	}
	if tagsResp.Name != "team/service" || len(tagsResp.Tags) != 2 || tagsResp.Tags[0] != "latest" || tagsResp.Tags[1] != "v1.0.0" {
		t.Fatalf("unexpected tags/list response: %+v", tagsResp)
	}
}

func TestProxyAndGroupResolution(t *testing.T) {
	d := New()
	rt := newMockRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "oci-hosted", Format: "oci", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "oci-proxy", Format: "oci", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "oci-group", Format: "oci", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, proxy}

	upBlob := []byte("upstream-oci-layer")
	upBlobHex := sha256Hex(upBlob)
	upManifest := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json"}`)
	upManifestHex := sha256Hex(upManifest)

	rt.upstream["v2/library/alpine/blobs/sha256:"+upBlobHex] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/octet-stream",
			Body:        io.NopCloser(bytes.NewReader(upBlob)),
		}, nil
	}
	rt.upstream["v2/library/alpine/manifests/3.20"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/vnd.docker.distribution.manifest.v2+json",
			Body:        io.NopCloser(bytes.NewReader(upManifest)),
		}, nil
	}

	// Pull manifest through group -> proxies & caches.
	mReq := httptest.NewRequest(http.MethodGet, "/v2/oci-group/library/alpine/manifests/3.20", nil)
	mRec := httptest.NewRecorder()
	d.ServeV2(mRec, mReq, group, "library/alpine/manifests/3.20", domain.Principal{}, "https://arka.local", rt)
	if mRec.Code != http.StatusOK || mRec.Header().Get("Docker-Content-Digest") != "sha256:"+upManifestHex {
		t.Fatalf("group proxy manifest failed: status=%d digest=%q", mRec.Code, mRec.Header().Get("Docker-Content-Digest"))
	}

	// Pull blob through group -> proxies & caches.
	bReq := httptest.NewRequest(http.MethodGet, "/v2/oci-group/library/alpine/blobs/sha256:"+upBlobHex, nil)
	bRec := httptest.NewRecorder()
	d.ServeV2(bRec, bReq, group, "library/alpine/blobs/sha256:"+upBlobHex, domain.Principal{}, "https://arka.local", rt)
	if bRec.Code != http.StatusOK || !bytes.Equal(bRec.Body.Bytes(), upBlob) {
		t.Fatalf("group proxy blob failed: status=%d body=%q", bRec.Code, bRec.Body.String())
	}
}

func TestParsePathAndSnippets(t *testing.T) {
	d := New()
	desc := d.Descriptor()
	if desc.Name != "oci" || desc.DisplayName != "OCI / Docker" || !desc.Capabilities.Hosted || !desc.Capabilities.Proxy || !desc.Capabilities.Group || !desc.Capabilities.NexusPathCompat {
		t.Fatalf("unexpected descriptor: %+v", desc)
	}

	clean, coord, err := d.ParsePath("manifests/tags/org/app/v2.0")
	if err != nil || clean != "manifests/tags/org/app/v2.0" {
		t.Fatalf("unexpected ParsePath: %q %v", clean, err)
	}
	if coord == nil || coord.Namespace != "org/app" || coord.Name != "org/app" || coord.Version != "v2.0" {
		t.Fatalf("unexpected coord: %+v", coord)
	}
	if _, _, err := d.ParsePath("blobs/../secret"); err == nil {
		t.Fatal("expected traversal rejected")
	}

	snippets := d.ClientSnippets("https://registry.example.com", domain.Repository{Name: "docker-hosted", Type: domain.RepoTypeHosted})
	joined := ""
	for _, s := range snippets {
		joined += s.Content + "\n"
	}
	for _, want := range []string{"docker login", "docker tag", "docker push", "docker pull"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in ClientSnippets, got:\n%s", want, joined)
		}
	}
}

type ociDownloadRuntime struct {
	*mockRuntime
	optedIn bool
}

func (rt *ociDownloadRuntime) ServeAsset(w http.ResponseWriter, req *http.Request, repo domain.Repository, path string, opts spi.ServeAssetOptions) error {
	rt.optedIn = opts.AllowPresignRedirect
	return spi.ServeAsset(w, req, rt.mockRuntime, repo, path, opts)
}

func TestOCIBlobAndManifestConditionalRanges(t *testing.T) {
	rt := &ociDownloadRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))
	for _, object := range []struct {
		assetPath, route, mediaType string
		presign                     bool
	}{
		{"blobs/" + digest, "v2/example/blobs/sha256:" + digest, "application/octet-stream", true},
		{"manifests/tags/example/latest", "v2/example/manifests/latest", "application/vnd.oci.image.index.v1+json", false},
	} {
		if _, err := rt.PutAsset(context.Background(), spi.PutAssetRequest{
			Repository: repo, RelPath: object.assetPath, ContentType: object.mediaType, Body: strings.NewReader("abcdef"),
		}); err != nil {
			t.Fatal(err)
		}
		for _, tt := range []struct {
			header, value string
			status        int
			body          string
		}{
			{"If-None-Match", `W/"sha256:` + digest + `"`, http.StatusNotModified, ""},
			{"Range", "bytes=2-4", http.StatusPartialContent, "cde"},
			{"Range", "bytes=6-", http.StatusRequestedRangeNotSatisfiable, `{"errors":[{"code":"UNKNOWN","message":"requested range not satisfiable"}]}`},
		} {
			req := httptest.NewRequest(http.MethodGet, "/"+object.route, nil)
			req.Header.Set(tt.header, tt.value)
			rec := httptest.NewRecorder()
			New().Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: object.route}, rt)
			contentType := object.mediaType
			if tt.status == http.StatusRequestedRangeNotSatisfiable {
				contentType = "application/json"
				if rec.Header().Get("Content-Range") != "bytes */6" {
					t.Fatalf("416 headers = %v", rec.Header())
				}
			}
			if rec.Code != tt.status || rec.Body.String() != tt.body || rt.optedIn != object.presign ||
				rec.Header().Get("Docker-Content-Digest") != "sha256:"+digest ||
				rec.Header().Get("Content-Type") != contentType ||
				rec.Header().Get("Docker-Distribution-Api-Version") != "registry/2.0" {
				t.Fatalf("%s: status = %d, body = %q, headers = %v, presign = %v", object.route, rec.Code, rec.Body.String(), rec.Header(), rt.optedIn)
			}
		}
	}
}

func TestOCIProxyCachesTagByDigestAndVerifiesDigestRequests(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
	const manifest = `{"schemaVersion":2}`
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	newUpstream := func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader(manifest))}, nil
	}
	rt.upstream["v2/example/manifests/latest"] = newUpstream
	wrong := strings.Repeat("a", 64)
	rt.upstream["v2/example/manifests/sha256:"+wrong] = newUpstream
	driver := New()
	for _, tt := range []struct {
		ref    string
		status int
	}{
		{"latest", http.StatusOK},
		{"sha256:" + digest, http.StatusOK},
		{"sha256:" + wrong, http.StatusNotFound},
	} {
		route := "v2/example/manifests/" + tt.ref
		rec := httptest.NewRecorder()
		driver.Serve(rec, httptest.NewRequest(http.MethodGet, "/"+route, nil), spi.ProtocolRequest{Repository: repo, RelPath: route}, rt)
		if rec.Code != tt.status {
			t.Fatalf("%s: status = %d, body = %q", tt.ref, rec.Code, rec.Body.String())
		}
		if tt.status == http.StatusOK && rec.Header().Get("Docker-Content-Digest") != "sha256:"+digest {
			t.Fatalf("%s: unexpected digest headers = %v", tt.ref, rec.Header())
		}
		if tt.status == http.StatusNotFound && !strings.Contains(rec.Body.String(), `"code":"MANIFEST_UNKNOWN"`) {
			t.Fatalf("%s: OCI error envelope = %s", tt.ref, rec.Body.String())
		}
	}
}
