package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
)

type apiTokenTestStore struct {
	wave1TestStore
	tokens     []domain.APIToken
	deletes    int
	userWrites int
}

func (s *apiTokenTestStore) CreateUser(_ context.Context, user domain.User) (domain.User, error) {
	s.userWrites++
	s.users[user.ID] = user
	return user, nil
}

func (s *apiTokenTestStore) UpdateUser(ctx context.Context, user domain.User) (domain.User, error) {
	s.userWrites++
	return s.wave1TestStore.UpdateUser(ctx, user)
}

func (s *apiTokenTestStore) CreateAPIToken(_ context.Context, token domain.APIToken) (domain.APIToken, error) {
	s.tokens = append(s.tokens, token)
	return token, nil
}

func (s *apiTokenTestStore) FindActiveAPITokenByHash(ctx context.Context, hash string) (domain.APIToken, domain.User, error) {
	for _, token := range s.tokens {
		if token.TokenHash == hash {
			u, err := s.GetUser(ctx, token.UserID)
			return token, u, err
		}
	}
	return domain.APIToken{}, domain.User{}, domain.Unauthorized("invalid token")
}

func (s *apiTokenTestStore) TouchAPIToken(context.Context, domain.TokenID) error { return nil }

func (s *apiTokenTestStore) ListUserAPITokens(_ context.Context, userID domain.UserID) ([]domain.APIToken, error) {
	var tokens []domain.APIToken
	for _, token := range s.tokens {
		if token.UserID == userID {
			tokens = append(tokens, token)
		}
	}
	return tokens, nil
}

func (s *apiTokenTestStore) ListUsers(context.Context) ([]domain.User, error) { return nil, nil }

func (s *apiTokenTestStore) UserCapabilities(context.Context, domain.UserID) ([]string, error) {
	return []string{domain.CapRepoAdmin, domain.CapRoutingManage}, nil
}

func (s *apiTokenTestStore) RepositoryStats(context.Context, domain.RepoID) (int64, int64, error) {
	return 0, 0, nil
}

func (s *apiTokenTestStore) InsertAuditEvent(context.Context, domain.AuditEvent) error { return nil }

func (s *apiTokenTestStore) DeleteAssetByPath(context.Context, domain.RepoID, string) error {
	s.deletes++
	return nil
}

func TestAPITokenScopesHTTP(t *testing.T) {
	admin := domain.User{ID: domain.NewUserID(), Username: "admin", Role: domain.RoleAdmin}
	member := domain.User{ID: domain.NewUserID(), Username: "member", Role: domain.RoleMember, PasswordHash: "existing-hash"}
	store := &apiTokenTestStore{wave1TestStore: wave1TestStore{
		users:       map[domain.UserID]domain.User{admin.ID: admin, member.ID: member},
		repo:        domain.Repository{ID: domain.NewRepoID(), Name: "private", Format: "raw", Type: domain.RepoTypeHosted, Online: true},
		memberGrant: &domain.Grant{Permission: domain.PermRead, PathPrefix: "allowed/"},
	}}
	authorization := auth.NewService(store, "test-key", 0)
	kernel := core.NewKernel(core.KernelOptions{Store: store, Auth: authorization})
	server := NewServer(ServerOptions{Kernel: kernel})
	session := func(user domain.User) string {
		t.Helper()
		token, _, err := authorization.IssueSessionToken(user)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	adminSession, memberSession := session(admin), session(member)

	request := func(token, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, r)
		return w
	}

	expectStatus := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		if w.Code != want {
			t.Fatalf("status=%d want=%d body=%s", w.Code, want, w.Body.String())
		}
	}
	expectProblem := func(t *testing.T, w *httptest.ResponseRecorder, code domain.ErrorCode) {
		t.Helper()
		var response api.ProblemError
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.Code != string(code) || response.RequestID == "" || response.Status != w.Code {
			t.Fatalf("expected a problem response with %s and request ID, got %+v", code, response)
		}
	}
	const tokensPath = "/api/v1/tokens"
	for _, scopes := range []string{`["unknown"]`, `["read","unknown"]`, `["Read"]`, `[" write"]`, `[""]`, `[null]`, `[4]`, `"admin"`} {
		t.Run("invalid scopes "+scopes, func(t *testing.T) {
			w := request(adminSession, http.MethodPost, tokensPath, `{"name":"ci","scopes":`+scopes+`}`)
			if w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
				t.Fatalf("unexpected outcome for invalid scope: %d %s", w.Code, w.Body.String())
			}
			expectProblem(t, w, domain.ErrCodeInvalidInput)
			if len(store.tokens) != 0 {
				t.Fatal("invalid token reached storage")
			}
		})
	}

	create := func(owner, payload string, scopes []string) string {
		t.Helper()
		w := request(owner, http.MethodPost, tokensPath, payload)
		expectStatus(w, http.StatusCreated)
		var response api.CreateAPITokenResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(response.Token.Scopes, scopes) || response.Token.Scopes == nil || response.Plaintext == "" {
			t.Fatalf("unexpected scopes %v or missing credential", response.Token.Scopes)
		}
		return response.Plaintext
	}
	read := create(adminSession, `{"name":"reader","scopes":["read"]}`, []string{"read"})
	write := create(adminSession, `{"name":"writer","scopes":["read","write"]}`, []string{"read", "write"})
	adminToken := create(adminSession, `{"name":"admin","scopes":["admin"]}`, []string{"admin"})
	memberToken := create(memberSession, `{"name":"member","scopes":["admin"]}`, []string{"admin"})
	readMember := create(memberSession, `{"name":"delegated reader","scopes":["read"]}`, []string{"read"})
	limitedMember := create(memberSession, `{"name":"delegated member","scopes":["write"]}`, []string{"write"})
	empty := create(adminSession, `{"name":"legacy","scopes":[]}`, []string{})
	omitted := create(adminSession, `{"name":"console default"}`, []string{})

	repoPath := "/api/v1/repositories/" + store.repo.ID.String()
	w := request(read, http.MethodGet, repoPath, "")
	expectStatus(w, http.StatusOK)
	var repo api.Repository
	if err := json.Unmarshal(w.Body.Bytes(), &repo); err != nil || !slices.Equal(repo.AllowedActions, []string{"read"}) {
		t.Fatalf("read token repository actions=%v err=%v", repo.AllowedActions, err)
	}
	expectStatus(request(readMember, http.MethodGet, repoPath, ""), http.StatusOK)
	grant := store.memberGrant
	store.memberGrant = nil
	for _, token := range []string{readMember, limitedMember} {
		w = request(token, http.MethodGet, repoPath, "")
		expectStatus(w, http.StatusForbidden)
		expectProblem(t, w, domain.ErrCodeForbidden)
	}
	expectStatus(request(memberToken, http.MethodGet, repoPath, ""), http.StatusOK)
	store.memberGrant = grant
	w = request(read, http.MethodGet, tokensPath, "")
	expectStatus(w, http.StatusOK)
	var list api.APITokenList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || list.Total != 5 || !slices.Equal(list.Items[1].Scopes, []string{"read", "write"}) {
		t.Fatalf("token list=%+v err=%v", list, err)
	}
	w = request(read, http.MethodGet, "/api/v1/auth/me", "")
	expectStatus(w, http.StatusOK)
	var principal api.CurrentPrincipal
	if err := json.Unmarshal(w.Body.Bytes(), &principal); err != nil || slices.Contains(principal.Capabilities, domain.CapRepoAdmin) {
		t.Fatalf("principal capabilities=%v err=%v", principal.Capabilities, err)
	}
	for _, tc := range []struct {
		token, method, path, body string
	}{
		{read, http.MethodDelete, repoPath + "/assets?path=allowed/a.txt", ""},
		{read, http.MethodGet, "/api/v1/users", ""},
		{write, http.MethodGet, "/api/v1/users", ""},
		{limitedMember, http.MethodGet, "/api/v1/routing-rules", ""},
		{limitedMember, http.MethodPut, repoPath + "/grants", "{}"},
		{memberToken, http.MethodGet, "/api/v1/users", ""},
		{memberToken, http.MethodDelete, repoPath + "/assets?path=allowed/a.txt", ""},
		{adminToken, http.MethodPost, tokensPath, `{"name":"new credential"}`},
		{adminToken, http.MethodDelete, tokensPath + "/" + store.tokens[0].ID.String(), ""},
		{adminToken, http.MethodPost, "/api/v1/users", `{"username":"new-admin","role":"admin","password":"new-password"}`},
		{adminToken, http.MethodPatch, "/api/v1/users/" + member.ID.String(), `{"displayName":"must not persist","password":"new-password"}`},
	} {
		w := request(tc.token, tc.method, tc.path, tc.body)
		expectStatus(w, http.StatusForbidden)
		expectProblem(t, w, domain.ErrCodeForbidden)
	}
	if store.deletes != 0 {
		t.Fatal("denied request deleted an asset")
	}
	if store.userWrites != 0 || len(store.users) != 2 || store.users[member.ID] != member {
		t.Fatal("denied credential operation wrote to the identity store")
	}
	expectStatus(request(adminToken, http.MethodPatch, "/api/v1/users/"+member.ID.String(), `{"displayName":"updated"}`), http.StatusOK)
	if got := store.users[member.ID]; store.userWrites != 1 || got.DisplayName != "updated" || got.PasswordHash != member.PasswordHash {
		t.Fatal("profile-only update did not preserve the password")
	}
	expectStatus(request(write, http.MethodDelete, repoPath+"/assets?path=allowed/a.txt", ""), http.StatusNoContent)
	store.memberGrant.Permission = domain.PermWrite
	expectStatus(request(limitedMember, http.MethodDelete, repoPath+"/assets?path=allowed/a.txt", ""), http.StatusNoContent)
	w = request(limitedMember, http.MethodDelete, repoPath+"/assets?path=denied/a.txt", "")
	expectStatus(w, http.StatusForbidden)
	expectProblem(t, w, domain.ErrCodeForbidden)
	if store.deletes != 2 {
		t.Fatalf("write scoped tokens deleted %d assets, want 2", store.deletes)
	}
	for _, token := range []string{adminToken, empty, omitted} {
		expectStatus(request(token, http.MethodGet, "/api/v1/users", ""), http.StatusOK)
	}
}
