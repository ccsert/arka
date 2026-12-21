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
	user       domain.User
	artifact   domain.Artifact
	assets     []domain.Asset
	assetReads int
}

func (s *assetDetailStore) GetUser(context.Context, domain.UserID) (domain.User, error) {
	return s.user, nil
}

func (s *assetDetailStore) InsertAuditEvent(context.Context, domain.AuditEvent) error {
	return nil
}

func (s *assetDetailStore) GetRepository(context.Context, domain.RepoID) (domain.Repository, error) {
	return s.repo, nil
}

func (s *assetDetailStore) GetUserRepoGrant(context.Context, domain.UserID, domain.RepoID) (domain.Grant, bool, error) {
	return domain.Grant{Permission: domain.PermRead, PathPrefix: "visible/"}, true, nil
}

func (s *assetDetailStore) GetArtifactByID(context.Context, domain.RepoID, domain.ArtifactID) (domain.Artifact, error) {
	return s.artifact, nil
}

func (s *assetDetailStore) ListAssetsByArtifact(context.Context, domain.RepoID, domain.ArtifactID) ([]domain.Asset, error) {
	return s.assets, nil
}

func (s *assetDetailStore) GetAssetByPath(_ context.Context, _ domain.RepoID, path string) (domain.Asset, error) {
	s.assetReads++
	for _, asset := range s.assets {
		if asset.Path == path {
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
