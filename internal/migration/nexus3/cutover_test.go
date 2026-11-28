package nexus3

import (
	"crypto/sha1"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestCutoverReadsNexus3761MavenRepositorySettings(t *testing.T) {
	for _, tt := range []struct {
		name, settings string
		want           bool
	}{
		{"online", `{"name":"maven-releases","format":"maven2","type":"hosted","online":true,"storage":{"writePolicy":"ALLOW_ONCE"}}`, true},
		{"offline", `{"name":"maven-releases","format":"maven2","type":"hosted","online":false,"storage":{"writePolicy":"ALLOW_ONCE"}}`, false},
		{"missing online", `{"name":"maven-releases","format":"maven2","type":"hosted","storage":{"writePolicy":"ALLOW_ONCE"}}`, false},
		{"wrong identity", `{"name":"other-release","format":"maven2","type":"hosted","online":true,"storage":{"writePolicy":"ALLOW_ONCE"}}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/service/rest/v1/repositories/maven-releases":
					_, _ = io.WriteString(w, `{"name":"maven-releases","format":"maven2","type":"hosted","attributes":{}}`)
				case "/service/rest/v1/repositories/maven/hosted/maven-releases":
					_, _ = io.WriteString(w, tt.settings)
				case "/service/rest/v1/routing-rules":
					_, _ = io.WriteString(w, "[]")
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			var plan spi.MigrationCutoverPlan
			New().planCutoverRepository(t.Context(), domain.MigrationSource{BaseURL: server.URL}, "maven-releases",
				domain.Repository{Format: "maven", Type: domain.RepoTypeHosted, Online: true}, &plan)
			if plan.RepositoryValid != tt.want || tt.want && plan.WritePolicy != domain.WriteOnce ||
				!tt.want && plan.Items[len(plan.Items)-1].Status != spi.MigrationBlocked {
				t.Fatalf("unexpected plan: %+v", plan)
			}
		})
	}
}

func TestRestoresOnlyChecksumVerifiedNexus3761NPMPackument(t *testing.T) {
	const stored = `{"dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"dist":{"tarball":"http://nexus/repository/npm/@acme/pkg/-/pkg-1.0.0.tgz"}}}}`
	serving := `{"_id":"@acme/pkg",` + stored[1:]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, serving)
	}))
	defer server.Close()

	d := New()
	source := domain.MigrationSource{BaseURL: server.URL}
	for _, tt := range []struct {
		name, format, path, checksum, want string
	}{
		{"stored match", "npm", "@acme/pkg", fmt.Sprintf("%x", sha1.Sum([]byte(stored))), stored},
		{"rewritten URL", "npm", "@acme/pkg", fmt.Sprintf("%x", sha1.Sum([]byte("different origin"))), serving},
		{"wrong package", "npm", "@acme/other", fmt.Sprintf("%x", sha1.Sum([]byte(stored))), serving},
		{"other format", "raw", "@acme/pkg", fmt.Sprintf("%x", sha1.Sum([]byte(stored))), serving},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rc, _, err := d.DownloadAsset(t.Context(), source, spi.RemoteAsset{
				Path: tt.path, SourceFormat: tt.format, DownloadURL: server.URL,
				SizeBytes: int64(len(stored)), ContentType: "application/json", SHA1: tt.checksum,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer rc.Close()
			body, err := io.ReadAll(rc)
			if err != nil || string(body) != tt.want {
				t.Fatalf("got %q, %v; want %q", body, err, tt.want)
			}
		})
	}
}

func TestCutoverNormalizesNexusPrivilegeActionCase(t *testing.T) {
	repo := domain.Repository{Format: "maven", Type: domain.RepoTypeHosted}
	privileges := map[string]nexusPrivilege{"public-release": {
		Type: "repository-content-selector", Repository: "maven-releases", Format: "maven2",
		ContentSelector: "public", Actions: []string{"BROWSE", "READ"},
	}}
	items := make(map[string]spi.MigrationItem)
	grants, reason := roleGrants([]string{"public-release"}, privileges, items, map[string]bool{"public": true},
		"maven-releases", repo)
	if reason != "" || len(grants) != 1 || grants[0].Selector != "public" || grants[0].Permission != domain.PermRead ||
		items["public-release"].Status != spi.MigrationSucceeded {
		t.Fatalf("unexpected mapping: %+v, %+v, %q", grants, items, reason)
	}
}

func TestCutoverRecognizesOnlyTheExistingNexusBootstrapAdministrator(t *testing.T) {
	user := nexusUser{UserID: "admin", Source: "default", Status: "active", Roles: []string{"nx-admin"}}
	role := nexusRole{ID: "nx-admin", Source: "default", ReadOnly: true, Privileges: []string{"nx-all"}}
	privilege := nexusPrivilege{Name: "nx-all", Type: "wildcard", Pattern: "nexus:*", ReadOnly: true}
	anonymous := false
	data := nexusSecurity{
		users: []nexusUser{user}, roles: []nexusRole{role}, privileges: []nexusPrivilege{privilege},
	}
	data.anonymous.Enabled = &anonymous
	for _, tt := range []struct {
		name, collector string
		customRole      bool
		want            bool
	}{
		{"built in collector", "admin", false, true},
		{"different collector", "some-user", false, false},
		{"modified role", "admin", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			data.roles[0].ReadOnly = !tt.customRole
			var plan spi.MigrationCutoverPlan
			planSecurity(&plan, data, "raw", domain.Repository{}, tt.collector)
			if len(plan.Users) != 1 || plan.Users[0].RequireExistingAdministrator != tt.want || len(plan.Teams) != 0 {
				t.Fatalf("unexpected bootstrap projection: %+v", plan)
			}
		})
	}
}
