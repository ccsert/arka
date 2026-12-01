package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveAPITokenScopeProtocolBoundaries(t *testing.T) {
	f := newOperationsFixture(t)
	f.kernel.Formats().MustRegister(conan.New())
	f.kernel.Formats().MustRegister(npm.New())
	f.kernel.Formats().MustRegister(oci.New())
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel}).Handler())
	defer server.Close()
	endpoint := ociTestEndpoint{server: server, headers: http.Header{"Content-Type": {"application/json"}}}

	const username, password = "scope-member", "scope-test-password"
	member, err := f.auth.CreateUser(f.ctx, api.CreateUserRequest{Username: username, Password: password, Role: "member"})
	mustOperations(t, err)
	team, err := f.auth.CreateTeam(f.ctx, api.CreateTeamRequest{Name: "scope-publishers-" + member.ID, Capabilities: []string{domain.CapRepoAdmin}})
	mustOperations(t, err)
	mustOperations(t, f.auth.AddTeamMember(f.ctx, team.ID, member.ID))
	createRepo := func(name, format string, grant bool) api.Repository {
		t.Helper()
		repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: name, Format: format, Type: "hosted"})
		mustOperations(t, err)
		if grant {
			_, err = f.auth.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{TeamID: team.ID, Permission: "write"})
			mustOperations(t, err)
		}
		return repo
	}
	rawRepo := createRepo("scope-raw", "raw", true)
	conanRepo := createRepo("scope-conan", "conan", true)
	ociRepo := createRepo("scope-oci", "oci", true)
	npmRepo := createRepo("scope-npm", "npm", true)
	privateRepo := createRepo("scope-private", "raw", false)

	login, err := client.New(server.URL, "").Login(f.ctx, api.LoginRequest{Username: username, Password: password})
	mustOperations(t, err)
	memberClient := client.New(server.URL, login.Token)
	createToken := func(c *client.Client, name string, scopes ...string) string {
		t.Helper()
		token, err := c.CreateMyToken(f.ctx, api.CreateAPITokenRequest{Name: name, Scopes: scopes})
		mustOperations(t, err)
		return token.Plaintext
	}
	read := createToken(memberClient, "read", "read")
	write := createToken(memberClient, "write", "write")
	legacy := createToken(memberClient, "legacy")
	admin := createToken(f.auth, "admin", "admin")

	memberID, err := domain.ParseUserID(member.ID)
	mustOperations(t, err)
	before, err := f.db.GetUser(f.ctx, memberID)
	mustOperations(t, err)
	endpoint.request(t, http.MethodPost, "/api/v1/users", admin, `{"username":"unwanted-admin","password":"test-password","role":"admin"}`, http.StatusForbidden)
	endpoint.request(t, http.MethodPatch, "/api/v1/users/"+member.ID, admin, `{"password":"test-password","displayName":"unwanted"}`, http.StatusForbidden)
	if _, err := f.db.GetUserByUsername(f.ctx, "unwanted-admin"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("unexpected user creation result: %v", err)
	}
	after, err := f.db.GetUser(f.ctx, memberID)
	mustOperations(t, err)
	if after.PasswordHash != before.PasswordHash || after.DisplayName != before.DisplayName {
		t.Fatal("denied password update altered the stored user")
	}
	for _, credential := range []string{read, write} {
		endpoint.request(t, http.MethodGet, "/api/v1/repositories/"+privateRepo.ID, credential, "", http.StatusForbidden)
		_, body := endpoint.request(t, http.MethodGet, "/api/v1/repositories", credential, "", http.StatusOK)
		var list api.RepositoryList
		mustOperations(t, json.Unmarshal(body, &list))
		if list.Total != 4 || slices.ContainsFunc(list.Items, func(repo api.Repository) bool { return repo.ID == privateRepo.ID }) {
			t.Fatalf("repository list exposed metadata or count for repositories without read access: %s", body)
		}
	}

	rawPath := "/repository/" + rawRepo.Name + "/v2/users/authenticate"
	endpoint.request(t, http.MethodPut, rawPath, write, "raw content", http.StatusCreated)
	_, body := endpoint.request(t, http.MethodGet, rawPath, username+":"+read, "", http.StatusOK)
	if string(body) != "raw content" {
		t.Fatalf("unexpected Raw asset body: %q", body)
	}
	conanPath := "/repository/" + conanRepo.Name + "/v2/users/authenticate"
	h, _ := endpoint.request(t, http.MethodGet, conanPath, username+":"+read, "", http.StatusUnauthorized)
	if h.Get("WWW-Authenticate") != `Basic realm="Arka"` {
		t.Fatalf("unexpected Conan challenge: %q", h.Get("WWW-Authenticate"))
	}
	endpoint.request(t, http.MethodGet, conanPath, username+":"+legacy, "", http.StatusOK)

	ociScope := "repository:" + ociRepo.Name + "/image:pull,push"
	h, body = endpoint.request(t, http.MethodGet, ociTokenPath(ociScope), username+":"+read, "", http.StatusUnauthorized)
	var rejection struct {
		Errors []struct{ Code string } `json:"errors"`
	}
	mustOperations(t, json.Unmarshal(body, &rejection))
	if h.Get("WWW-Authenticate") != `Basic realm="Arka"` || h.Get("Content-Type") != "application/json" ||
		len(rejection.Errors) != 1 || rejection.Errors[0].Code != "UNAUTHORIZED" {
		t.Fatalf("unexpected OCI rejection: %v %s", h, body)
	}
	endpoint.token(t, ociScope, username+":"+legacy)
	uploadPath := "/v2/" + ociRepo.Name + "/image/blobs/uploads/"
	endpoint.request(t, http.MethodPost, uploadPath, read, "", http.StatusForbidden)
	h, _ = endpoint.request(t, http.MethodPost, uploadPath, write, "", http.StatusAccepted)
	uploadURL, err := url.Parse(h.Get("Location"))
	mustOperations(t, err)
	if h.Get("Docker-Upload-UUID") == "" || uploadURL.Path == "" {
		t.Fatalf("missing OCI upload location: %v", h)
	}
	endpoint.request(t, http.MethodPatch, uploadURL.RequestURI(), read, "blocked", http.StatusForbidden)
	endpoint.request(t, http.MethodPatch, uploadURL.RequestURI(), write, "allowed", http.StatusAccepted)

	npmPath := "/repository/" + npmRepo.Name + "/scope-package"
	const publish = `{"name":"scope-package","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"scope-package","version":"1.0.0","dist":{"tarball":"http://placeholder/scope-package-1.0.0.tgz"}}},"_attachments":{"scope-package-1.0.0.tgz":{"content_type":"application/octet-stream","data":"YXJrYQ=="}}}`
	endpoint.request(t, http.MethodPut, npmPath, read, publish, http.StatusForbidden)
	endpoint.request(t, http.MethodPut, npmPath, write, publish, http.StatusOK)
	endpoint.request(t, http.MethodGet, npmPath, read, "", http.StatusOK)
	mustOperations(t, f.auth.RemoveTeamMember(f.ctx, team.ID, member.ID))
	endpoint.request(t, http.MethodGet, rawPath, username+":"+read, "", http.StatusForbidden)
	endpoint.request(t, http.MethodPost, uploadPath, write, "", http.StatusForbidden)
}
