package maven

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type storedMavenObj struct {
	asset domain.Asset
	data  []byte
}

type mockMavenRuntime struct {
	mu       sync.RWMutex
	assets   map[domain.RepoID]map[string]storedMavenObj
	groupMap map[domain.RepoID][]domain.Repository
	upstream map[string]func() (*spi.UpstreamResponse, error)
	authErr  error
}

func newMockMavenRuntime() *mockMavenRuntime {
	return &mockMavenRuntime{
		assets:   make(map[domain.RepoID]map[string]storedMavenObj),
		groupMap: make(map[domain.RepoID][]domain.Repository),
		upstream: make(map[string]func() (*spi.UpstreamResponse, error)),
	}
}

func (m *mockMavenRuntime) putWithTime(repo domain.Repository, relPath, contentType string, data []byte, ts time.Time) {
	s256 := sha256.Sum256(data)
	s1 := sha1.Sum(data)
	sm := md5.Sum(data)
	asset := domain.Asset{
		ID:          domain.NewAssetID(),
		RepoID:      repo.ID,
		Path:        relPath,
		ContentType: contentType,
		SizeBytes:   int64(len(data)),
		SHA256:      hex.EncodeToString(s256[:]),
		SHA1:        hex.EncodeToString(s1[:]),
		MD5:         hex.EncodeToString(sm[:]),
		CreatedAt:   ts,
		UpdatedAt:   ts,
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.assets[repo.ID] == nil {
		m.assets[repo.ID] = make(map[string]storedMavenObj)
	}
	m.assets[repo.ID][relPath] = storedMavenObj{asset: asset, data: data}
}

func (m *mockMavenRuntime) PutAsset(_ context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	data, err := io.ReadAll(req.Body)
	if err != nil {
		return domain.Asset{}, err
	}
	now := time.Now().UTC()
	m.putWithTime(req.Repository, req.RelPath, req.ContentType, data, now)
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.assets[req.Repository.ID][req.RelPath].asset, nil
}

func (m *mockMavenRuntime) GetAsset(_ context.Context, repo domain.Repository, relPath string) (domain.Asset, io.ReadCloser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.assets[repo.ID][relPath]
	if !ok {
		return domain.Asset{}, nil, domain.NotFound("not found")
	}
	return obj.asset, io.NopCloser(bytes.NewReader(obj.data)), nil
}

func (m *mockMavenRuntime) HeadAsset(_ context.Context, repo domain.Repository, relPath string) (domain.Asset, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	obj, ok := m.assets[repo.ID][relPath]
	if !ok {
		return domain.Asset{}, domain.NotFound("not found")
	}
	return obj.asset, nil
}

func (m *mockMavenRuntime) DeleteAsset(_ context.Context, repo domain.Repository, relPath string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.assets[repo.ID], relPath)
	return nil
}

func (m *mockMavenRuntime) ListAssets(_ context.Context, repoID domain.RepoID, prefix string, limit int) ([]domain.Asset, error) {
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

func (m *mockMavenRuntime) WalkRepositoryAssets(ctx context.Context, repoID domain.RepoID, prefix string, visit func(domain.Asset) error) error {
	assets, err := m.ListAssets(ctx, repoID, prefix, 0)
	if err != nil {
		return err
	}
	for _, a := range assets {
		if err := visit(a); err != nil {
			return err
		}
	}
	return nil
}

func (m *mockMavenRuntime) ResolveGroupMembers(_ context.Context, group domain.Repository, _ domain.Principal) ([]domain.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.groupMap[group.ID], nil
}

func (m *mockMavenRuntime) FetchUpstream(_ context.Context, _ domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	m.mu.RLock()
	fn, ok := m.upstream[relPath]
	m.mu.RUnlock()
	if !ok {
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	return fn()
}

func (m *mockMavenRuntime) Authorize(_ context.Context, _ domain.Principal, _ domain.Repository, _ domain.Permission) error {
	return m.authErr
}

func (m *mockMavenRuntime) PublishEvent(_ context.Context, _ spi.Event) {}

func TestGenerateMavenMetadata(t *testing.T) {
	t1 := time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 5, 20, 14, 30, 45, 0, time.UTC)

	assets := []domain.Asset{
		{Path: "com/acme/demo/1.10.0/demo-1.10.0.jar", UpdatedAt: t1},
		{Path: "com/acme/demo/1.2.0/demo-1.2.0.jar", UpdatedAt: t1},
		{Path: "com/acme/demo/1.2.0/demo-1.2.0.pom", UpdatedAt: t1},
		{Path: "com/acme/demo/1.0.0-SNAPSHOT/demo-1.0.0-SNAPSHOT.jar", UpdatedAt: t1},
		{Path: "com/acme/demo/1.0.0/demo-1.0.0.jar", UpdatedAt: t1},
		{Path: "com/acme/demo/2.0.0-SNAPSHOT/demo-2.0.0-SNAPSHOT.jar", UpdatedAt: t2},
		// Direct file at artifact root (not a version subdir) must be ignored.
		{Path: "com/acme/demo/maven-metadata.xml", UpdatedAt: t2},
		// Deeper nested path (unrelated child artifact) must be ignored.
		{Path: "com/acme/demo/sub/1.0.0/sub-1.0.0.jar", UpdatedAt: t2},
		// Unrelated prefix must be ignored.
		{Path: "com/other/demo/9.9.9/demo-9.9.9.jar", UpdatedAt: t2},
	}

	meta := GenerateMavenMetadata("com.acme", "demo", assets)
	if meta.GroupID != "com.acme" || meta.ArtifactID != "demo" {
		t.Fatalf("unexpected GAV: %+v", meta)
	}
	wantVersions := []string{"1.0.0-SNAPSHOT", "1.0.0", "1.2.0", "1.10.0", "2.0.0-SNAPSHOT"}
	if !reflect.DeepEqual(meta.Versioning.Versions, wantVersions) {
		t.Fatalf("versions mismatch: got %v, want %v", meta.Versioning.Versions, wantVersions)
	}
	if meta.Versioning.Latest != "2.0.0-SNAPSHOT" {
		t.Fatalf("expected latest=2.0.0-SNAPSHOT, got %q", meta.Versioning.Latest)
	}
	if meta.Versioning.Release != "1.10.0" {
		t.Fatalf("expected release=1.10.0, got %q", meta.Versioning.Release)
	}
	if meta.Versioning.LastUpdated != "20260520143045" {
		t.Fatalf("expected lastUpdated=20260520143045, got %q", meta.Versioning.LastUpdated)
	}

	raw, err := MarshalMavenMetadata(meta)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	roundTrip, err := ParseMavenMetadata(raw)
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	if !reflect.DeepEqual(roundTrip.Versioning.Versions, wantVersions) {
		t.Fatalf("round-trip versions mismatch: got %v", roundTrip.Versioning.Versions)
	}
}

func TestMergeMavenMetadata(t *testing.T) {
	doc1 := &MavenMetadata{
		GroupID:    "com.acme",
		ArtifactID: "sdk",
		Versioning: MavenVersioning{
			Latest:      "1.2.0",
			Release:     "1.2.0",
			Versions:    []string{"1.0.0", "1.2.0"},
			LastUpdated: "20260101120000",
		},
	}
	doc2 := &MavenMetadata{
		GroupID:    "com.acme",
		ArtifactID: "sdk",
		Versioning: MavenVersioning{
			Latest:      "2.0.0-SNAPSHOT",
			Release:     "1.10.0",
			Versions:    []string{"1.2.0", "1.10.0", "2.0.0-SNAPSHOT"},
			LastUpdated: "20260615091530",
		},
	}

	merged := MergeMavenMetadata(nil, doc1, doc2)
	if merged.GroupID != "com.acme" || merged.ArtifactID != "sdk" {
		t.Fatalf("unexpected merged GAV: %+v", merged)
	}
	want := []string{"1.0.0", "1.2.0", "1.10.0", "2.0.0-SNAPSHOT"}
	if !reflect.DeepEqual(merged.Versioning.Versions, want) {
		t.Fatalf("merged versions mismatch: got %v, want %v", merged.Versioning.Versions, want)
	}
	if merged.Versioning.Latest != "2.0.0-SNAPSHOT" {
		t.Fatalf("expected latest=2.0.0-SNAPSHOT, got %q", merged.Versioning.Latest)
	}
	if merged.Versioning.Release != "1.10.0" {
		t.Fatalf("expected release=1.10.0, got %q", merged.Versioning.Release)
	}
	if merged.Versioning.LastUpdated != "20260615091530" {
		t.Fatalf("expected lastUpdated=20260615091530, got %q", merged.Versioning.LastUpdated)
	}
}

func TestServeHostedGeneratedMetadataAndChecksums(t *testing.T) {
	d := New()
	rt := newMockMavenRuntime()
	repo := domain.Repository{
		ID:     domain.NewRepoID(),
		Name:   "maven-releases",
		Format: "maven",
		Type:   domain.RepoTypeHosted,
	}

	t1 := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 4, 2, 11, 22, 33, 0, time.UTC)
	rt.putWithTime(repo, "com/acme/demo/1.0.0/demo-1.0.0.jar", "application/java-archive", []byte("jar1"), t1)
	rt.putWithTime(repo, "com/acme/demo/1.2.0/demo-1.2.0.jar", "application/java-archive", []byte("jar2"), t2)

	// GET maven-metadata.xml (no explicit XML stored -> dynamically generated)
	req := httptest.NewRequest(http.MethodGet, "/repository/maven-releases/com/acme/demo/maven-metadata.xml", nil)
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "com/acme/demo/maven-metadata.xml",
	}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for generated metadata, got %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/xml" {
		t.Fatalf("unexpected content-type: %q", ct)
	}

	xmlBytes := rec.Body.Bytes()
	parsed, err := ParseMavenMetadata(xmlBytes)
	if err != nil {
		t.Fatalf("failed to parse generated metadata: %v\n%s", err, string(xmlBytes))
	}
	if parsed.GroupID != "com.acme" || parsed.ArtifactID != "demo" ||
		parsed.Versioning.Latest != "1.2.0" || parsed.Versioning.Release != "1.2.0" ||
		!reflect.DeepEqual(parsed.Versioning.Versions, []string{"1.0.0", "1.2.0"}) ||
		parsed.Versioning.LastUpdated != "20260402112233" {
		t.Fatalf("unexpected generated metadata: %+v", parsed)
	}

	// HEAD maven-metadata.xml returns headers and empty body.
	headReq := httptest.NewRequest(http.MethodHead, "/repository/maven-releases/com/acme/demo/maven-metadata.xml", nil)
	headRec := httptest.NewRecorder()
	d.Serve(headRec, headReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "com/acme/demo/maven-metadata.xml",
	}, rt)
	if headRec.Code != http.StatusOK || headRec.Body.Len() != 0 {
		t.Fatalf("HEAD metadata failed: status=%d bodyLen=%d", headRec.Code, headRec.Body.Len())
	}

	// Verify synthetic .sha1, .md5, .sha256 match the exact served metadata bytes.
	wantSHA1 := sha1.Sum(xmlBytes)
	wantMD5 := md5.Sum(xmlBytes)
	wantSHA256 := sha256.Sum256(xmlBytes)
	cases := []struct {
		ext  string
		want string
	}{
		{".sha1", hex.EncodeToString(wantSHA1[:])},
		{".md5", hex.EncodeToString(wantMD5[:])},
		{".sha256", hex.EncodeToString(wantSHA256[:])},
	}
	for _, tc := range cases {
		cReq := httptest.NewRequest(http.MethodGet, "/repository/maven-releases/com/acme/demo/maven-metadata.xml"+tc.ext, nil)
		cRec := httptest.NewRecorder()
		d.Serve(cRec, cReq, spi.ProtocolRequest{
			Repository: repo,
			RelPath:    "com/acme/demo/maven-metadata.xml" + tc.ext,
		}, rt)
		if cRec.Code != http.StatusOK || cRec.Body.String() != tc.want {
			t.Fatalf("checksum %s mismatch: status=%d got=%q want=%q", tc.ext, cRec.Code, cRec.Body.String(), tc.want)
		}
	}

	// Non-existent artifact metadata returns 404.
	missReq := httptest.NewRequest(http.MethodGet, "/repository/maven-releases/com/acme/missing/maven-metadata.xml", nil)
	missRec := httptest.NewRecorder()
	d.Serve(missRec, missReq, spi.ProtocolRequest{
		Repository: repo,
		RelPath:    "com/acme/missing/maven-metadata.xml",
	}, rt)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing metadata, got %d", missRec.Code)
	}
}

func TestServeHostedMergesExplicitMetadataWithAssets(t *testing.T) {
	d := New()
	rt := newMockMavenRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "maven-hosted", Format: "maven", Type: domain.RepoTypeHosted}

	explicitXML := `<?xml version="1.0" encoding="UTF-8"?>
<metadata>
  <groupId>com.acme</groupId>
  <artifactId>lib</artifactId>
  <versioning>
    <latest>1.0.0</latest>
    <release>1.0.0</release>
    <versions>
      <version>1.0.0</version>
    </versions>
    <lastUpdated>20260101000000</lastUpdated>
  </versioning>
</metadata>`
	rt.putWithTime(repo, "com/acme/lib/maven-metadata.xml", "application/xml", []byte(explicitXML), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	// Newer version uploaded without updating explicit metadata.
	rt.putWithTime(repo, "com/acme/lib/1.1.0/lib-1.1.0.jar", "application/java-archive", []byte("jar-1.1"), time.Date(2026, 2, 2, 3, 4, 5, 0, time.UTC))

	req := httptest.NewRequest(http.MethodGet, "/repository/maven-hosted/com/acme/lib/maven-metadata.xml", nil)
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{Repository: repo, RelPath: "com/acme/lib/maven-metadata.xml"}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	parsed, err := ParseMavenMetadata(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	want := []string{"1.0.0", "1.1.0"}
	if !reflect.DeepEqual(parsed.Versioning.Versions, want) || parsed.Versioning.Latest != "1.1.0" || parsed.Versioning.Release != "1.1.0" || parsed.Versioning.LastUpdated != "20260202030405" {
		t.Fatalf("unexpected merged hosted metadata: %+v", parsed)
	}
}

func TestServeGroupMetadataMergeAndChecksums(t *testing.T) {
	d := New()
	rt := newMockMavenRuntime()

	hosted := domain.Repository{ID: domain.NewRepoID(), Name: "maven-hosted", Format: "maven", Type: domain.RepoTypeHosted}
	hostedSnaps := domain.Repository{ID: domain.NewRepoID(), Name: "maven-snapshots", Format: "maven", Type: domain.RepoTypeHosted}
	proxy := domain.Repository{ID: domain.NewRepoID(), Name: "maven-central", Format: "maven", Type: domain.RepoTypeProxy}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "maven-public", Format: "maven", Type: domain.RepoTypeGroup}
	rt.groupMap[group.ID] = []domain.Repository{hosted, hostedSnaps, proxy}

	// Hosted member 1 has 1.2.0 and 1.10.0 (no explicit maven-metadata.xml).
	rt.putWithTime(hosted, "org/example/app/1.2.0/app-1.2.0.jar", "application/java-archive", []byte("h1"), time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))
	rt.putWithTime(hosted, "org/example/app/1.10.0/app-1.10.0.jar", "application/java-archive", []byte("h2"), time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC))

	// Hosted member 2 has 2.0.0-SNAPSHOT.
	rt.putWithTime(hostedSnaps, "org/example/app/2.0.0-SNAPSHOT/app-2.0.0-SNAPSHOT.jar", "application/java-archive", []byte("s1"), time.Date(2026, 7, 1, 12, 34, 56, 0, time.UTC))

	// Proxy member has upstream metadata with 1.0.0 and overlapping 1.2.0.
	upstreamMeta := `<?xml version="1.0" encoding="UTF-8"?>
<metadata>
  <groupId>org.example</groupId>
  <artifactId>app</artifactId>
  <versioning>
    <latest>1.2.0</latest>
    <release>1.2.0</release>
    <versions>
      <version>1.0.0</version>
      <version>1.2.0</version>
    </versions>
    <lastUpdated>20260201080000</lastUpdated>
  </versioning>
</metadata>`
	rt.upstream["org/example/app/maven-metadata.xml"] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{
			StatusCode:  http.StatusOK,
			ContentType: "application/xml",
			Body:        io.NopCloser(strings.NewReader(upstreamMeta)),
		}, nil
	}

	req := httptest.NewRequest(http.MethodGet, "/repository/maven-public/org/example/app/maven-metadata.xml", nil)
	rec := httptest.NewRecorder()
	d.Serve(rec, req, spi.ProtocolRequest{
		Repository: group,
		RelPath:    "org/example/app/maven-metadata.xml",
	}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for group metadata, got %d: %s", rec.Code, rec.Body.String())
	}

	mergedXML := rec.Body.Bytes()
	parsed, err := ParseMavenMetadata(mergedXML)
	if err != nil {
		t.Fatalf("parse merged group metadata failed: %v", err)
	}
	wantVersions := []string{"1.0.0", "1.2.0", "1.10.0", "2.0.0-SNAPSHOT"}
	if !reflect.DeepEqual(parsed.Versioning.Versions, wantVersions) {
		t.Fatalf("group versions mismatch: got %v, want %v", parsed.Versioning.Versions, wantVersions)
	}
	if parsed.Versioning.Latest != "2.0.0-SNAPSHOT" {
		t.Fatalf("expected group latest=2.0.0-SNAPSHOT, got %q", parsed.Versioning.Latest)
	}
	if parsed.Versioning.Release != "1.10.0" {
		t.Fatalf("expected group release=1.10.0, got %q", parsed.Versioning.Release)
	}
	if parsed.Versioning.LastUpdated != "20260701123456" {
		t.Fatalf("expected group lastUpdated=20260701123456, got %q", parsed.Versioning.LastUpdated)
	}

	// Synthesized .sha1 on group metadata must match the merged XML!
	sum := sha1.Sum(mergedXML)
	wantSHA1 := hex.EncodeToString(sum[:])

	shaReq := httptest.NewRequest(http.MethodGet, "/repository/maven-public/org/example/app/maven-metadata.xml.sha1", nil)
	shaRec := httptest.NewRecorder()
	d.Serve(shaRec, shaReq, spi.ProtocolRequest{
		Repository: group,
		RelPath:    "org/example/app/maven-metadata.xml.sha1",
	}, rt)
	if shaRec.Code != http.StatusOK || shaRec.Body.String() != wantSHA1 {
		t.Fatalf("group metadata .sha1 mismatch: status=%d got=%q want=%q", shaRec.Code, shaRec.Body.String(), wantSHA1)
	}
}
