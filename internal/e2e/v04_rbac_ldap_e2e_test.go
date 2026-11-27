package e2e

import (
	"bytes"
	"encoding/asn1"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/nuget"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/rubygems"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/testutil/ldaptest"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresV04RBACLDAP(t *testing.T) {
	f := newOperationsFixture(t)
	_, err := f.db.Pool().Exec(f.ctx, "TRUNCATE teams, ldap_providers CASCADE")
	mustOperations(t, err)
	f.kernel.Formats().MustRegister(npm.New())
	f.kernel.Formats().MustRegister(nuget.New())
	f.kernel.Formats().MustRegister(oci.New())
	f.kernel.Formats().MustRegister(rubygems.New())
	ldap := auth.NewLDAPService(f.db, f.db, f.db)
	f.kernel.Auth().SetLDAPAuthenticator(ldap)
	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.db, LDAP: ldap}).Handler())
	defer srv.Close()
	admin := client.New(srv.URL, f.auth.Token)

	local, err := admin.Login(f.ctx, api.LoginRequest{Username: "admin", Password: "operations-test-password"})
	mustOperations(t, err)
	var directoryGroups atomic.Bool
	directoryGroups.Store(true)
	directory := ldaptest.Start(t, ldaptest.Options{Search: func(base string, scope int, filter asn1.RawValue) []ldaptest.Entry {
		if scope == 0 {
			return []ldaptest.Entry{{DN: base}}
		}
		attr, login := ldaptest.Assertion(filter)
		if attr != "uid" {
			return nil
		}
		username := login
		if login == "admin-alias" {
			username = "admin"
		}
		if username != "directory-user" && username != "admin" {
			return nil
		}
		attrs := map[string][]string{"uid": {username}, "cn": {"Directory User"}}
		if directoryGroups.Load() {
			attrs["memberOf"] = []string{"CN=Engineers,ou=People," + ldaptest.Base, "cn=Temporary," + ldaptest.Base}
		}
		return []ldaptest.Entry{{DN: "uid=" + username + "," + ldaptest.Base, Attrs: attrs}}
	}})
	p := api.UpsertLDAPProviderRequest{Name: "corp", URL: directory, UserBaseDN: ldaptest.Base,
		UserFilter: "(uid=%s)", BindDN: ldaptest.BindDN, BindPassword: ldaptest.BindPassword}
	response := v04Request(t, srv, admin.Token, nil, http.MethodPost, "/api/v1/auth/ldap/providers", v04JSON(t, p), http.StatusOK)
	if bytes.Contains(response, []byte(ldaptest.BindPassword)) || bytes.Contains(response, []byte(`"bindPassword"`)) {
		t.Fatalf("provider response exposed the bind password")
	}
	var provider api.LDAPProvider
	mustOperations(t, json.Unmarshal(response, &provider))
	if !provider.HasBindPassword {
		t.Fatal("expected stored bind password")
	}
	p.BindPassword = ""
	updated, err := admin.UpsertLDAPProvider(f.ctx, p)
	mustOperations(t, err)
	if updated.ID != provider.ID || !updated.HasBindPassword {
		t.Fatalf("provider upsert did not preserve secret presence or id: %+v", updated)
	}
	checked, err := admin.TestLDAPProvider(f.ctx, updated.ID)
	mustOperations(t, err)
	if !checked.Success {
		t.Fatalf("LDAP connection check failed: %+v", checked)
	}
	lpd, err := admin.ListLDAPProviders(f.ctx)
	mustOperations(t, err)
	if lpd.Total != 1 || !lpd.Items[0].HasBindPassword {
		t.Fatalf("provider list: %+v", lpd)
	}
	if _, err := admin.Login(f.ctx, api.LoginRequest{Username: "admin", Password: ldaptest.UserPassword}); err == nil {
		t.Fatal("directory password authenticated local admin")
	}
	if _, err := admin.Login(f.ctx, api.LoginRequest{Username: "admin-alias", Password: ldaptest.UserPassword}); err == nil {
		t.Fatal("directory alias authenticated local admin")
	}
	if _, err := admin.Login(f.ctx, api.LoginRequest{Username: "admin", Password: "operations-test-password"}); err != nil {
		t.Fatalf("local password stopped working: %v", err)
	}

	team, err := admin.CreateTeam(f.ctx, api.CreateTeamRequest{Name: "engineering", ExternalGroups: []string{"engineers"}})
	mustOperations(t, err)
	temp, err := admin.CreateTeam(f.ctx, api.CreateTeamRequest{Name: "temporary", ExternalGroups: []string{"CN=Temporary," + ldaptest.Base}})
	mustOperations(t, err)
	adminTeam, err := admin.CreateTeam(f.ctx, api.CreateTeamRequest{Name: "operators", Role: "admin"})
	mustOperations(t, err)
	description := "Platform operators"
	adminTeam, err = admin.UpdateTeam(f.ctx, adminTeam.ID, api.UpdateTeamRequest{Description: &description})
	mustOperations(t, err)
	if adminTeam.Description != description || adminTeam.Role != "admin" {
		t.Fatalf("team patch: %+v", adminTeam)
	}
	login, err := admin.Login(f.ctx, api.LoginRequest{Username: "directory-user", Password: ldaptest.UserPassword})
	mustOperations(t, err)
	member := client.New(srv.URL, login.Token)
	assertTeamSource(t, f, admin, team.ID, "ldap")
	assertTeamSource(t, f, admin, temp.ID, "ldap")
	mustOperations(t, admin.AddTeamMember(f.ctx, team.ID, login.User.ID))
	mustOperations(t, admin.AddTeamMember(f.ctx, adminTeam.ID, login.User.ID))
	withAdmin, err := member.Login(f.ctx, api.LoginRequest{Username: "directory-user", Password: ldaptest.UserPassword})
	mustOperations(t, err)
	if withAdmin.User.Role != "admin" {
		t.Fatalf("expected inherited admin role: %+v", withAdmin.User)
	}
	member.Token = withAdmin.Token
	list, err := member.ListTeams(f.ctx)
	mustOperations(t, err)
	if list.Total != 3 {
		t.Fatalf("team list: %+v", list)
	}
	mustOperations(t, admin.RemoveTeamMember(f.ctx, adminTeam.ID, login.User.ID))
	v04Request(t, srv, member.Token, nil, http.MethodGet, "/api/v1/teams", nil, http.StatusForbidden)
	var me api.CurrentPrincipal
	mustOperations(t, json.Unmarshal(v04Request(t, srv, member.Token, nil, http.MethodGet, "/api/v1/auth/me", nil, http.StatusOK), &me))
	if me.Role != "member" || len(me.Teams) != 2 {
		t.Fatalf("live principal: %+v", me)
	}
	directoryGroups.Store(false)
	_, err = member.Login(f.ctx, api.LoginRequest{Username: "directory-user", Password: ldaptest.UserPassword})
	mustOperations(t, err)
	assertTeamSource(t, f, admin, team.ID, "manual")
	assertTeamSource(t, f, admin, temp.ID, "")

	// OIDC reconciliation shares the same store and only replaces its own source.
	uid, err := domain.ParseUserID(login.User.ID)
	mustOperations(t, err)
	mustOperations(t, f.db.SyncExternalTeamMemberships(f.ctx, uid, "oidc", []string{"CN=Temporary," + ldaptest.Base, "Engineers"}))
	assertTeamSource(t, f, admin, temp.ID, "oidc")
	mustOperations(t, f.db.SyncExternalTeamMemberships(f.ctx, uid, "ldap", nil))
	assertTeamSource(t, f, admin, temp.ID, "oidc")
	mustOperations(t, f.db.SyncExternalTeamMemberships(f.ctx, uid, "oidc", nil))
	assertTeamSource(t, f, admin, temp.ID, "")
	assertTeamSource(t, f, admin, team.ID, "manual")

	t.Run("scoped protocols and repository listings", func(t *testing.T) {
		repo := func(name, format string) api.Repository {
			r, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: format})
			mustOperations(t, err)
			return r
		}
		grant := func(r api.Repository, permission, prefix string) api.Grant {
			g, err := admin.UpsertRepositoryGrant(f.ctx, r.ID, api.UpsertGrantRequest{TeamID: team.ID, Permission: permission, PathPrefix: prefix})
			mustOperations(t, err)
			if g.TeamID != team.ID || g.UserID != "" || g.PathPrefix != prefix {
				t.Fatalf("team grant response: %+v", g)
			}
			return g
		}
		raw := repo("rbac-raw", "raw")
		primary := grant(raw, "write", "team-a/")
		if repeat := grant(raw, "write", "team-a/"); repeat.ID != primary.ID {
			t.Fatalf("upsert inserted a second grant: %+v", repeat)
		}
		direct, err := admin.UpsertRepositoryGrant(f.ctx, raw.ID, api.UpsertGrantRequest{UserID: login.User.ID, Permission: "read", PathPrefix: "direct/"})
		mustOperations(t, err)
		if direct.UserID != login.User.ID || direct.TeamID != "" {
			t.Fatalf("direct grant response: %+v", direct)
		}
		for _, subject := range []api.UpsertGrantRequest{
			{Permission: "read"}, {UserID: login.User.ID, TeamID: team.ID, Permission: "read"},
			{TeamID: team.ID, Permission: "read", PathPrefix: "../bad"},
		} {
			v04Request(t, srv, admin.Token, nil, http.MethodPut, "/api/v1/repositories/"+raw.ID+"/grants", v04JSON(t, subject), http.StatusBadRequest)
		}
		base := "/repository/" + raw.Name + "/"
		v04Request(t, srv, member.Token, nil, http.MethodPut, base+"team-a/visible.txt", []byte("visible"), http.StatusCreated)
		v04Request(t, srv, member.Token, nil, http.MethodPut, base+"other/hidden.txt", []byte("bad"), http.StatusForbidden)
		v04Request(t, srv, admin.Token, nil, http.MethodPut, base+"other/hidden.txt", []byte("hidden"), http.StatusCreated)
		v04Request(t, srv, admin.Token, nil, http.MethodPut, base+"direct/visible.txt", []byte("direct"), http.StatusCreated)
		if got := v04Request(t, srv, "", []string{"directory-user", ldaptest.UserPassword}, http.MethodGet, base+"team-a/visible.txt", nil, http.StatusOK); string(got) != "visible" {
			t.Fatalf("wrong byte response: %q", got)
		}
		v04Request(t, srv, member.Token, nil, http.MethodGet, base+"direct/visible.txt", nil, http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodGet, base+"other/hidden.txt", nil, http.StatusForbidden)
		v04Request(t, srv, member.Token, nil, http.MethodGet, "/api/v1/repositories/"+raw.ID, nil, http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodGet, "/api/v1/repositories/"+raw.ID+"/snippets", nil, http.StatusOK)
		var assets api.AssetList
		listPath := "/api/v1/repositories/" + raw.ID + "/assets?limit=1&offset=1"
		data := v04Request(t, srv, member.Token, nil, http.MethodGet, listPath, nil, http.StatusOK)
		mustOperations(t, json.Unmarshal(data, &assets))
		if assets.Total != 2 || len(assets.Items) != 1 || assets.Items[0].Path != "team-a/visible.txt" {
			t.Fatalf("scoped page leaked or skipped results: %+v", assets)
		}
		v04Request(t, srv, member.Token, nil, http.MethodDelete, "/api/v1/repositories/"+raw.ID+"/assets?path=other/hidden.txt", nil, http.StatusForbidden)

		hidden := repo("rbac-hidden-member", "raw")
		v04Request(t, srv, admin.Token, nil, http.MethodPut, "/repository/"+hidden.Name+"/team-a/inaccessible.txt", []byte("hidden member"), http.StatusCreated)
		group, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{
			Name: "rbac-raw-group", Format: "raw", Type: "group", MemberIDs: []string{hidden.ID, raw.ID},
		})
		mustOperations(t, err)
		grant(group, "read", "team-a/")
		v04Request(t, srv, member.Token, nil, http.MethodGet, "/repository/"+group.Name+"/team-a/visible.txt", nil, http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodGet, "/repository/"+group.Name+"/team-a/inaccessible.txt", nil, http.StatusNotFound)

		mvn := repo("rbac-maven", "maven")
		grant(mvn, "write", "com.company.*")
		path := "/repository/" + mvn.Name + "/"
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"com/company/app/1.0/app-1.0.jar", []byte("jar"), http.StatusCreated)
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"com/others/app/1.0/app-1.0.jar", []byte("jar"), http.StatusForbidden)
		v04Request(t, srv, admin.Token, nil, http.MethodPut, path+"com/others/app/1.0/app-1.0.jar", []byte("jar"), http.StatusCreated)
		var artifacts api.ArtifactList
		mustOperations(t, json.Unmarshal(v04Request(t, srv, member.Token, nil, http.MethodGet,
			"/api/v1/repositories/"+mvn.ID+"/artifacts", nil, http.StatusOK), &artifacts))
		if artifacts.Total != 1 || artifacts.Items[0].Namespace != "com.company" {
			t.Fatalf("artifact listing: %+v", artifacts)
		}

		n := repo("rbac-npm", "npm")
		grant(n, "write", "@corp/*")
		path = "/repository/" + n.Name + "/"
		publish := []byte(`{"versions":{"1.0.0":{"name":"@corp/pkg","version":"1.0.0"}},"_attachments":{"pkg-1.0.0.tgz":{"data":"dGd6"}}}`)
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"@corp/pkg", publish, http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodGet, path+"@corp/pkg/-/pkg-1.0.0.tgz", nil, http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"@other/pkg", publish, http.StatusForbidden)

		gems := repo("rbac-gems", "rubygems")
		grant(gems, "write", "gems/corp-*")
		path = "/repository/" + gems.Name + "/"
		v04Request(t, srv, member.Token, nil, http.MethodPost, path+"api/v1/gems", buildGemFixture(t, "other-widget", "1.0.0"), http.StatusForbidden)
		v04Request(t, srv, member.Token, nil, http.MethodPost, path+"api/v1/gems", buildGemFixture(t, "corp-widget", "1.0.0"), http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodGet, path+"gems/corp-widget-1.0.0.gem", nil, http.StatusOK)
		v04Request(t, srv, admin.Token, nil, http.MethodGet, path+"gems/other-widget-1.0.0.gem", nil, http.StatusNotFound)

		dotnet := repo("rbac-nuget", "nuget")
		grant(dotnet, "write", "corp.*")
		path = "/repository/" + dotnet.Name + "/"
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"api/v2/package",
			buildNupkgFixture(t, "Other.Widget", "1.0.0"), http.StatusForbidden)
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"api/v2/package",
			buildNupkgFixture(t, "Corp.Widget", "1.0.0"), http.StatusCreated)

		registry := repo("rbac-registry", "oci")
		grant(registry, "write", "corp/*")
		path = "/v2/" + registry.Name + "/"
		manifest := []byte(`{"schemaVersion":2,"layers":[]}`)
		v04Request(t, srv, member.Token, nil, http.MethodPut, path+"corp/app/manifests/latest", manifest, http.StatusCreated)
		v04Request(t, srv, member.Token, nil, http.MethodGet, path+"corp/app/manifests/latest", nil, http.StatusOK)
		v04Request(t, srv, member.Token, nil, http.MethodGet, path+"other/app/manifests/latest", nil, http.StatusForbidden)
		v04Request(t, srv, member.Token, nil, http.MethodPost, path+"corp/app/blobs/uploads/", nil, http.StatusForbidden)

		v04Request(t, srv, admin.Token, nil, http.MethodDelete,
			"/api/v1/repositories/"+hidden.ID+"/grants/"+direct.ID, nil, http.StatusNotFound)
		mustOperations(t, admin.DeleteRepositoryGrant(f.ctx, raw.ID, direct.ID))
		v04Request(t, srv, member.Token, nil, http.MethodGet, base+"direct/visible.txt", nil, http.StatusForbidden)
	})
	mustOperations(t, admin.DeleteTeam(f.ctx, adminTeam.ID))
	mustOperations(t, admin.DeleteLDAPProvider(f.ctx, provider.ID))
	v04Request(t, srv, local.Token, nil, http.MethodPost, "/api/v1/auth/ldap/providers/"+provider.ID+"/test", nil, http.StatusNotFound)
}

func assertTeamSource(t *testing.T, f operationsFixture, c *client.Client, teamID, source string) {
	t.Helper()
	team, err := c.GetTeam(f.ctx, teamID)
	mustOperations(t, err)
	if source == "" && team.MemberCount == 0 && len(team.Members) == 0 {
		return
	}
	if source == "" || team.MemberCount != 1 || len(team.Members) != 1 || team.Members[0].Source != source {
		t.Fatalf("team members=%+v, expected source %q", team.Members, source)
	}
}

func v04JSON(t *testing.T, input any) []byte {
	t.Helper()
	body, err := json.Marshal(input)
	mustOperations(t, err)
	return body
}

func v04Request(t *testing.T, srv *httptest.Server, token string, basic []string, method, path string, body []byte, want int) []byte {
	t.Helper()
	r, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
	mustOperations(t, err)
	if strings.HasPrefix(path, "/api/") && body != nil {
		r.Header.Set("Content-Type", "application/json")
	} else if body != nil {
		r.Header.Set("Content-Type", "application/octet-stream")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	} else if len(basic) == 2 {
		r.SetBasicAuth(basic[0], basic[1])
	}
	res, err := srv.Client().Do(r)
	mustOperations(t, err)
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	mustOperations(t, err)
	if res.StatusCode != want {
		t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, res.StatusCode, want, raw)
	}
	return raw
}
