package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/config"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

type assetDetailStore struct {
	spi.Store
	repo       domain.Repository
	repos      map[domain.RepoID]domain.Repository
	user       domain.User
	grants     map[domain.RepoID]domain.Grant
	artifact   domain.Artifact
	artifacts  map[domain.RepoID]map[domain.ArtifactID]domain.Artifact
	assets     []domain.Asset
	assetReads int
}

func (s *assetDetailStore) GetUser(context.Context, domain.UserID) (domain.User, error) {
	return s.user, nil
}

func (s *assetDetailStore) InsertAuditEvent(context.Context, domain.AuditEvent) error {
	return nil
}

func (s *assetDetailStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	if s.repos != nil {
		if r, ok := s.repos[id]; ok {
			return r, nil
		}
		return domain.Repository{}, domain.NotFound("repository not found")
	}
	return s.repo, nil
}

func (s *assetDetailStore) GetUserRepoGrant(_ context.Context, _ domain.UserID, repoID domain.RepoID) (domain.Grant, bool, error) {
	if s.grants != nil {
		g, ok := s.grants[repoID]
		return g, ok, nil
	}
	return domain.Grant{Permission: domain.PermRead, PathPrefix: "visible/"}, true, nil
}

func (s *assetDetailStore) GetArtifactByID(_ context.Context, repoID domain.RepoID, id domain.ArtifactID) (domain.Artifact, error) {
	if s.artifacts != nil {
		if byRepo, ok := s.artifacts[repoID]; ok {
			if art, ok := byRepo[id]; ok {
				return art, nil
			}
		}
		return domain.Artifact{}, domain.NotFound("artifact not found")
	}
	return s.artifact, nil
}

func (s *assetDetailStore) ListAssetsByArtifact(_ context.Context, repoID domain.RepoID, artifactID domain.ArtifactID) ([]domain.Asset, error) {
	if s.repos == nil {
		return s.assets, nil
	}
	var out []domain.Asset
	for _, a := range s.assets {
		if a.RepoID == repoID && a.ArtifactID != nil && *a.ArtifactID == artifactID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *assetDetailStore) GetAssetByPath(_ context.Context, repoID domain.RepoID, path string) (domain.Asset, error) {
	s.assetReads++
	for _, asset := range s.assets {
		if (s.repos == nil || asset.RepoID == repoID) && asset.Path == path {
			return asset, nil
		}
	}
	return domain.Asset{}, domain.NotFound("asset not found")
}

func TestRepositoryAssetDetailScope(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "packages", Format: "test", Type: domain.RepoTypeHosted, Online: true}
	artifact := domain.Artifact{ID: domain.NewArtifactID(), RepoID: repo.ID, Name: "app", Version: "1", Attributes: json.RawMessage(`{"description":"example"}`)}
	store := &assetDetailStore{
		repo: repo, user: domain.User{ID: domain.NewUserID(), Username: "reader", Role: domain.RoleMember}, artifact: artifact,
	}
	for _, name := range []string{"visible/app core #1.txt", "visible/app.pom", "hidden/private.txt"} {
		store.assets = append(store.assets, domain.Asset{ID: domain.NewAssetID(), RepoID: repo.ID, ArtifactID: &artifact.ID, Path: name})
	}
	authorization := auth.NewService(store, "asset-details-test-signing-key", time.Hour)
	token, _, err := authorization.IssueSessionToken(store.user)
	if err != nil {
		t.Fatal(err)
	}
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: authorization, BaseURL: "https://repo.example"})
	server := NewServer(ServerOptions{Kernel: kernel})
	request := func(token, path string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/repositories/"+repo.ID.String()+"/assets/detail"+path, nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		return w
	}
	expect := func(w *httptest.ResponseRecorder, status int) {
		t.Helper()
		if w.Code != status {
			t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
		}
	}
	expect(request(token, ""), http.StatusUnprocessableEntity)
	expect(request(token, "?path=hidden/private.txt"), http.StatusForbidden)
	expect(request(token, "?path=hidden/missing.txt"), http.StatusForbidden)
	expect(request("", "?path=visible/app.pom"), http.StatusUnauthorized)
	if store.assetReads != 0 {
		t.Fatalf("rejected requests performed %d asset reads", store.assetReads)
	}
	ok := request(token, "?path="+url.QueryEscape(store.assets[0].Path))
	expect(ok, http.StatusOK)
	var detail api.AssetDetailResponse
	if err := json.Unmarshal(ok.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Artifact == nil || detail.Artifact.ID != artifact.ID.String() || detail.Security == nil ||
		detail.DownloadPath != "/repository/packages/visible/app%20core%20%231.txt" || len(detail.UsageSnippets) != 1 ||
		len(detail.SiblingAssets) != 1 || detail.SiblingAssets[0].Path != "visible/app.pom" {
		t.Fatalf("unexpected filtered asset detail: %s", ok.Body)
	}
	store.repo.AnonymousRead = true
	expect(request("", "?path=visible/app.pom"), http.StatusOK)
}

func TestRepositoryAssetDetailResolvesGroupMember(t *testing.T) {
	member1 := domain.Repository{ID: domain.NewRepoID(), Name: "hosted-primary", Format: "test", Type: domain.RepoTypeHosted, Online: true}
	member2 := domain.Repository{ID: domain.NewRepoID(), Name: "hosted-secondary", Format: "test", Type: domain.RepoTypeHosted, Online: true}
	deniedMember := domain.Repository{ID: domain.NewRepoID(), Name: "hosted-denied", Format: "test", Type: domain.RepoTypeHosted, Online: true}
	group := domain.Repository{
		ID: domain.NewRepoID(), Name: "team-group", Format: "test", Type: domain.RepoTypeGroup, Online: true,
		MemberIDs: []domain.RepoID{deniedMember.ID, member1.ID, member2.ID},
	}
	art1 := domain.Artifact{ID: domain.NewArtifactID(), RepoID: member1.ID, Name: "app", Version: "1.0.0"}
	art2 := domain.Artifact{ID: domain.NewArtifactID(), RepoID: member2.ID, Name: "fallback", Version: "2.0.0"}
	user := domain.User{ID: domain.NewUserID(), Username: "reader", Role: domain.RoleMember}
	store := &assetDetailStore{
		repos: map[domain.RepoID]domain.Repository{
			group.ID: group, deniedMember.ID: deniedMember, member1.ID: member1, member2.ID: member2,
		},
		user: user,
		grants: map[domain.RepoID]domain.Grant{
			group.ID:   {Permission: domain.PermRead, PathPrefix: "visible/"},
			member1.ID: {Permission: domain.PermRead, PathPrefix: "visible/"},
			member2.ID: {Permission: domain.PermRead, PathPrefix: "visible/"},
		},
		artifacts: map[domain.RepoID]map[domain.ArtifactID]domain.Artifact{
			member1.ID: {art1.ID: art1},
			member2.ID: {art2.ID: art2},
		},
		assets: []domain.Asset{
			{ID: domain.NewAssetID(), RepoID: deniedMember.ID, Path: "visible/app.txt", SHA256: "denied"},
			{ID: domain.NewAssetID(), RepoID: member1.ID, ArtifactID: &art1.ID, Path: "visible/app.txt", SHA256: "primary"},
			{ID: domain.NewAssetID(), RepoID: member1.ID, ArtifactID: &art1.ID, Path: "visible/app.pom", SHA256: "sibling"},
			{ID: domain.NewAssetID(), RepoID: member1.ID, ArtifactID: &art1.ID, Path: "hidden/secret.txt", SHA256: "secret"},
			{ID: domain.NewAssetID(), RepoID: member2.ID, Path: "visible/app.txt", SHA256: "shadowed"},
			{ID: domain.NewAssetID(), RepoID: member2.ID, ArtifactID: &art2.ID, Path: "visible/fallback.txt", SHA256: "secondary"},
		},
	}
	authorization := auth.NewService(store, "asset-details-group-test-key", time.Hour)
	token, _, err := authorization.IssueSessionToken(user)
	if err != nil {
		t.Fatal(err)
	}
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: authorization, BaseURL: "https://repo.example"})
	server := NewServer(ServerOptions{Kernel: kernel})

	request := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/repositories/"+group.ID.String()+"/assets/detail?path="+url.QueryEscape(path), nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		return w
	}

	// Denied path must fail closed before reading members.
	if w := request("hidden/secret.txt"); w.Code != http.StatusForbidden {
		t.Fatalf("denied group path: status %d, want 403: %s", w.Code, w.Body)
	}
	if store.assetReads != 0 {
		t.Fatalf("denied group path performed %d asset reads", store.assetReads)
	}

	// Priority resolution skips denied member and returns primary member's asset,
	// with group download URL & usage snippets and filtered sibling assets.
	w := request("visible/app.txt")
	if w.Code != http.StatusOK {
		t.Fatalf("group asset detail primary: status %d, want 200: %s", w.Code, w.Body)
	}
	var detail api.AssetDetailResponse
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Asset.RepoID != member1.ID.String() || detail.Asset.SHA256 != "primary" ||
		detail.RepoName != group.Name || detail.RepoType != string(domain.RepoTypeGroup) ||
		detail.DownloadPath != "/repository/team-group/visible/app.txt" ||
		detail.Artifact == nil || detail.Artifact.ID != art1.ID.String() ||
		len(detail.SiblingAssets) != 1 || detail.SiblingAssets[0].Path != "visible/app.pom" ||
		detail.SiblingAssets[0].DownloadURL != "https://repo.example/repository/team-group/visible/app.pom" {
		t.Fatalf("unexpected group primary detail: %+v", detail)
	}

	// Secondary fallback member resolves when absent from primary.
	w = request("visible/fallback.txt")
	if w.Code != http.StatusOK {
		t.Fatalf("group asset detail fallback: status %d, want 200: %s", w.Code, w.Body)
	}
	var fallback api.AssetDetailResponse
	if err := json.Unmarshal(w.Body.Bytes(), &fallback); err != nil {
		t.Fatal(err)
	}
	if fallback.Asset.RepoID != member2.ID.String() || fallback.Asset.SHA256 != "secondary" ||
		fallback.Artifact == nil || fallback.Artifact.ID != art2.ID.String() {
		t.Fatalf("unexpected group fallback detail: %+v", fallback)
	}

	// Missing asset in all readable members returns 404.
	if w := request("visible/missing.txt"); w.Code != http.StatusNotFound {
		t.Fatalf("missing group asset: status %d, want 404: %s", w.Code, w.Body)
	}
}

func TestMiddlewareCapturesClientIP(t *testing.T) {
	for _, tt := range []struct{ forward, real, remote, want string }{
		{"unknown, [2001:db8::1]:443, 192.0.2.99", "192.0.2.2", "127.0.0.1:8080", "127.0.0.1"},
		{"invalid, 8.8.8.800", "192.0.2.2:123", "127.0.0.1:8080", "127.0.0.1"},
		{"", "", "[2001:db8::2]:8080", "2001:db8::2"},
		{"", "", "invalid", ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		r.RemoteAddr = tt.remote
		r.Header.Set("X-Forwarded-For", tt.forward)
		r.Header.Set("X-Real-IP", tt.real)
		s := &Server{}
		withHardening(config.HTTPHardening{}, s.withMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			ctx := auth.WithResourceScope(r.Context(), auth.ResourceScope{Path: "pkg"})
			if got := auth.ClientIPFrom(ctx); got != tt.want {
				t.Errorf("%+v: client IP = %q", tt, got)
			}
		}), false), "").ServeHTTP(httptest.NewRecorder(), r)
	}
}
