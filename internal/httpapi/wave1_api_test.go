package httpapi

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
)

type wave1TestStore struct {
	spi.Store
	users       map[domain.UserID]domain.User
	repo        domain.Repository
	assets      []domain.Asset
	audits      []domain.AuditEvent
	lastFilter  domain.AuditEventFilter
	memberGrant *domain.Grant
}

func (s *wave1TestStore) GetUser(_ context.Context, id domain.UserID) (domain.User, error) {
	u, ok := s.users[id]
	if !ok {
		return domain.User{}, domain.NotFound("user not found")
	}
	return u, nil
}

func (s *wave1TestStore) InsertAuditEvent(context.Context, domain.AuditEvent) error {
	return nil
}

func (s *wave1TestStore) UpdateUser(_ context.Context, user domain.User) (domain.User, error) {
	if _, ok := s.users[user.ID]; !ok {
		return domain.User{}, domain.NotFound("user not found")
	}
	s.users[user.ID] = user
	return user, nil
}

func (s *wave1TestStore) GetRepository(_ context.Context, id domain.RepoID) (domain.Repository, error) {
	if id != s.repo.ID {
		return domain.Repository{}, domain.NotFound("repository not found")
	}
	return s.repo, nil
}

func (s *wave1TestStore) GetUserRepoGrant(_ context.Context, _ domain.UserID, _ domain.RepoID) (domain.Grant, bool, error) {
	if s.memberGrant == nil {
		return domain.Grant{}, false, nil
	}
	return *s.memberGrant, true, nil
}

func (s *wave1TestStore) ListAssets(_ context.Context, _ domain.RepoID, prefix string, limit, offset int) ([]domain.Asset, int64, error) {
	var matched []domain.Asset
	for _, a := range s.assets {
		if prefix == "" || strings.HasPrefix(a.Path, prefix) {
			matched = append(matched, a)
		}
	}
	return slicePage(matched, limit, offset), int64(len(matched)), nil
}

func (s *wave1TestStore) ListAssetsByArtifactPage(_ context.Context, _ domain.RepoID, artifactID domain.ArtifactID, prefix string, limit, offset int) ([]domain.Asset, int64, error) {
	var matched []domain.Asset
	for _, a := range s.assets {
		if a.ArtifactID == nil || *a.ArtifactID != artifactID {
			continue
		}
		if prefix != "" && !strings.HasPrefix(a.Path, prefix) {
			continue
		}
		matched = append(matched, a)
	}
	return slicePage(matched, limit, offset), int64(len(matched)), nil
}

func (s *wave1TestStore) QueryAuditEvents(_ context.Context, filter domain.AuditEventFilter) ([]domain.AuditEvent, int64, error) {
	s.lastFilter = filter
	var matched []domain.AuditEvent
	for _, ev := range s.audits {
		if filter.Query != "" {
			q := strings.ToLower(filter.Query)
			joined := strings.ToLower(ev.Actor + " " + ev.Action + " " + ev.ResourceType + " " + ev.ResourceID + " " + ev.RequestID)
			if !strings.Contains(joined, q) {
				continue
			}
		}
		if filter.Outcome != "" && !strings.EqualFold(ev.Outcome, filter.Outcome) {
			continue
		}
		if filter.Actor != "" && !strings.Contains(strings.ToLower(ev.Actor), strings.ToLower(filter.Actor)) {
			continue
		}
		if filter.Action != "" && !strings.Contains(strings.ToLower(ev.Action), strings.ToLower(filter.Action)) {
			continue
		}
		if filter.From != nil && ev.CreatedAt.Before(*filter.From) {
			continue
		}
		if filter.To != nil && ev.CreatedAt.After(*filter.To) {
			continue
		}
		matched = append(matched, ev)
	}
	return slicePage(matched, filter.Limit, filter.Offset), int64(len(matched)), nil
}

func slicePage[T any](items []T, limit, offset int) []T {
	if offset >= len(items) {
		return nil
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end]
}

func newWave1Harness(t *testing.T) (*Server, *wave1TestStore, string, string) {
	t.Helper()
	adminHash, err := auth.HashPassword("admin-secret-123")
	if err != nil {
		t.Fatal(err)
	}
	memberHash, err := auth.HashPassword("member-secret-123")
	if err != nil {
		t.Fatal(err)
	}
	admin := domain.User{ID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin, PasswordHash: adminHash}
	member := domain.User{ID: domain.NewUserID(), Username: "dev", Role: domain.RoleMember, PasswordHash: memberHash}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "maven-releases", Format: "test", Type: domain.RepoTypeHosted, Online: true}

	store := &wave1TestStore{
		users: map[domain.UserID]domain.User{admin.ID: admin, member.ID: member},
		repo:  repo,
	}
	authSvc := auth.NewService(store, "wave1-test-signing-key", time.Hour)
	adminTok, _, err := authSvc.IssueSessionToken(admin)
	if err != nil {
		t.Fatal(err)
	}
	memberTok, _, err := authSvc.IssueSessionToken(member)
	if err != nil {
		t.Fatal(err)
	}
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: authSvc, BaseURL: "https://arka.example"})
	srv := NewServer(ServerOptions{Kernel: kernel})
	return srv, store, adminTok, memberTok
}

func TestListRepositoryAssetsByArtifactID(t *testing.T) {
	srv, store, adminTok, memberTok := newWave1Harness(t)
	artA := domain.NewArtifactID()
	artB := domain.NewArtifactID()
	store.assets = []domain.Asset{
		{ID: domain.NewAssetID(), RepoID: store.repo.ID, ArtifactID: &artA, Path: "public/a-1.jar"},
		{ID: domain.NewAssetID(), RepoID: store.repo.ID, ArtifactID: &artA, Path: "public/a-1.pom"},
		{ID: domain.NewAssetID(), RepoID: store.repo.ID, ArtifactID: &artA, Path: "private/a-1.sig"},
		{ID: domain.NewAssetID(), RepoID: store.repo.ID, ArtifactID: &artB, Path: "public/b-2.jar"},
	}
	store.memberGrant = &domain.Grant{Permission: domain.PermRead, PathPrefix: "public/"}

	doGet := func(tok, query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/repositories/"+store.repo.ID.String()+"/assets"+query, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		return w
	}

	// Admin queries artA with pagination.
	res := doGet(adminTok, "?artifactId="+artA.String()+"&limit=2&offset=0")
	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	var list api.AssetList
	if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 3 || len(list.Items) != 2 {
		t.Fatalf("got total=%d len=%d, want 3 / 2", list.Total, len(list.Items))
	}

	// Scoped member only sees public/* assets of artA.
	scopedRes := doGet(memberTok, "?artifactId="+artA.String()+"&limit=10&offset=0")
	if scopedRes.Code != http.StatusOK {
		t.Fatalf("scoped status=%d body=%s", scopedRes.Code, scopedRes.Body.String())
	}
	var scopedList api.AssetList
	if err := json.Unmarshal(scopedRes.Body.Bytes(), &scopedList); err != nil {
		t.Fatal(err)
	}
	if scopedList.Total != 2 || len(scopedList.Items) != 2 {
		t.Fatalf("scoped total=%d len=%d, want 2 / 2", scopedList.Total, len(scopedList.Items))
	}

	// Invalid artifactId UUID returns 422 from Huma schema validation.
	bad := doGet(adminTok, "?artifactId=not-a-uuid")
	if bad.Code != http.StatusUnprocessableEntity && bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400/422 for invalid artifactId, got %d", bad.Code)
	}
}

func TestAuditQueryAndExport(t *testing.T) {
	srv, store, adminTok, memberTok := newWave1Harness(t)
	t1 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	store.audits = []domain.AuditEvent{
		{
			ID: domain.NewAuditEventID(), Actor: "admin", Action: "repository.create",
			ResourceType: "repository", ResourceID: store.repo.ID.String(), Outcome: "success",
			Detail: json.RawMessage(`{"name":"maven-releases"}`), RequestID: "req-1", CreatedAt: t1,
		},
		{
			ID: domain.NewAuditEventID(), Actor: "dev", Action: "asset.delete",
			ResourceType: "repository", ResourceID: store.repo.ID.String(), Outcome: "denied",
			Detail: json.RawMessage(`{"reason":"forbidden"}`), RequestID: "req-2", CreatedAt: t2,
		},
	}

	req := func(tok, target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		return w
	}

	// Non-admin rejected.
	if w := req(memberTok, "/api/v1/audits"); w.Code != http.StatusForbidden {
		t.Fatalf("member list audits = %d, want 403", w.Code)
	}
	if w := req(memberTok, "/api/v1/audits/export"); w.Code != http.StatusForbidden {
		t.Fatalf("member export audits = %d, want 403", w.Code)
	}

	// Server-side filter by outcome & date range.
	w := req(adminTok, "/api/v1/audits?outcome=denied&actor=dev&from=2026-11-05&to=2026-11-15")
	if w.Code != http.StatusOK {
		t.Fatalf("filtered audits = %d body=%s", w.Code, w.Body.String())
	}
	var list api.AuditEventList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Items) != 1 || list.Items[0].Actor != "dev" || list.Items[0].Outcome != "denied" {
		t.Fatalf("unexpected filtered audits: %+v", list)
	}

	// Invalid from > to rejected.
	if w := req(adminTok, "/api/v1/audits?from=2026-11-20&to=2026-11-01"); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid range = %d, want 400", w.Code)
	}

	// CSV export.
	csvRes := req(adminTok, "/api/v1/audits/export?format=csv&outcome=denied")
	if csvRes.Code != http.StatusOK {
		t.Fatalf("csv export = %d body=%s", csvRes.Code, csvRes.Body.String())
	}
	var export api.AuditExportResponse
	if err := json.Unmarshal(csvRes.Body.Bytes(), &export); err != nil {
		t.Fatal(err)
	}
	if export.Format != "csv" || export.Count != 1 || !strings.HasSuffix(export.Filename, ".csv") {
		t.Fatalf("unexpected csv export metadata: %+v", export)
	}
	records, err := csv.NewReader(strings.NewReader(export.Content)).ReadAll()
	if err != nil || len(records) != 2 || records[0][0] != "id" || records[1][2] != "dev" {
		t.Fatalf("unexpected csv records: %v err=%v", records, err)
	}

	// JSON export.
	jsonRes := req(adminTok, "/api/v1/audits/export?format=json&q=req-1")
	if jsonRes.Code != http.StatusOK {
		t.Fatalf("json export = %d body=%s", jsonRes.Code, jsonRes.Body.String())
	}
	var jsonExport api.AuditExportResponse
	if err := json.Unmarshal(jsonRes.Body.Bytes(), &jsonExport); err != nil {
		t.Fatal(err)
	}
	if jsonExport.Format != "json" || jsonExport.Count != 1 {
		t.Fatalf("unexpected json export: %+v", jsonExport)
	}
	var parsed api.AuditEventList
	if err := json.Unmarshal([]byte(jsonExport.Content), &parsed); err != nil || parsed.Total != 1 {
		t.Fatalf("invalid exported json content: %v %+v", err, parsed)
	}
}

func TestUserUpdateAndPasswordChange(t *testing.T) {
	srv, store, adminTok, memberTok := newWave1Harness(t)
	var adminID, memberID domain.UserID
	for id, u := range store.users {
		if u.Role == domain.RoleAdmin {
			adminID = id
		} else {
			memberID = id
		}
	}

	doJSON := func(method, path, tok string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		return w
	}

	// Member changes own password: wrong current password -> 401.
	w := doJSON(http.MethodPut, "/api/v1/auth/password", memberTok, api.ChangePasswordRequest{
		CurrentPassword: "wrong-password",
		NewPassword:     "new-secret-456",
	})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current password = %d, want 401", w.Code)
	}

	// Member changes own password: valid -> 204.
	w = doJSON(http.MethodPut, "/api/v1/auth/password", memberTok, api.ChangePasswordRequest{
		CurrentPassword: "member-secret-123",
		NewPassword:     "new-secret-456",
	})
	if w.Code != http.StatusNoContent {
		t.Fatalf("change password = %d body=%s", w.Code, w.Body.String())
	}
	if !auth.VerifyPassword(store.users[memberID].PasswordHash, "new-secret-456") {
		t.Fatal("password hash was not updated")
	}

	// Admin cannot disable self.
	disabled := true
	w = doJSON(http.MethodPatch, "/api/v1/users/"+adminID.String(), adminTok, api.UpdateUserRequest{Disabled: &disabled})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("self disable = %d, want 400", w.Code)
	}

	// Admin updates member email and disabled state.
	email := "dev@acme.io"
	w = doJSON(http.MethodPatch, "/api/v1/users/"+memberID.String(), adminTok, api.UpdateUserRequest{
		Email:    &email,
		Disabled: &disabled,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("update user = %d body=%s", w.Code, w.Body.String())
	}
	var updated api.User
	if err := json.Unmarshal(w.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Email != email || !updated.Disabled {
		t.Fatalf("unexpected updated user: %+v", updated)
	}
}
