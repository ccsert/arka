package e2e

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveProxyDiagnostics(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	c, ctx := f.server(t), f.ctx
	var calls atomic.Int64
	body := f.namespace + " cached"
	f.cleanupBlobs(t, []byte(body))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/origin/":
			if r.Method != "HEAD" {
				t.Error("probe should use HEAD")
			}
			w.WriteHeader(401)
		case "/origin/file":
			_, _ = io.WriteString(w, body)
		default:
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "diagnostics", Format: "raw", Type: "proxy", AnonymousRead: true, Upstream: &api.UpstreamConfigInput{URL: upstream.URL + "/origin", CacheTTLSeconds: 60, NegativeCacheTTLSec: 60}})
	mustV10(t, err)
	stats, err := c.GetProxyDiagnostics(ctx, r.ID)
	mustV10(t, err)
	if stats.Since != nil || stats.Probe != nil || calls.Load() != 0 {
		t.Fatal(stats)
	}
	check, err := c.CheckProxyUpstream(ctx, r.ID)
	mustV10(t, err)
	if check.Probe == nil || check.Probe.Reason != "credentials" || check.Probe.Status != 401 || calls.Load() != 1 {
		t.Fatal(check)
	}
	for range 2 {
		requireProxyResponse(t, c.BaseURL, r.Name, "file", 200, body)
		requireProxyResponse(t, c.BaseURL, r.Name, "absent", 404, "")
	}
	stats, err = c.GetProxyDiagnostics(ctx, r.ID)
	mustV10(t, err)
	if stats.Hits != 1 || stats.Misses != 1 || stats.NegativeHits != 1 || stats.Missing != 1 || stats.Failure == nil || stats.Failure.Status != 404 || calls.Load() != 3 {
		t.Fatal(stats, calls.Load())
	}
	_, err = c.UpdateRepository(ctx, r.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{OutboundBlocked: new(true)}})
	mustV10(t, err)
	check, err = c.CheckProxyUpstream(ctx, r.ID)
	mustV10(t, err)
	if check.Probe == nil || check.Probe.Reason != "blocked" || calls.Load() != 3 {
		t.Fatal(check)
	}
}

func TestLiveAssetDeleteImpact(t *testing.T) {
	f := newOperationsFixture(t)
	c, ctx := f.auth, f.ctx
	r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "usage-demo", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	for _, path := range []string{"ci/output", "private/copy"} {
		if f.put(t, r.Name, path, []byte("same"), "text/plain") != 201 {
			t.Fatal(path)
		}
	}
	other, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "other-private", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	if f.put(t, other.Name, "private/file", []byte("same"), "text/plain") != 201 {
		t.Fatal("other upload")
	}
	_, err = c.CreateBuild(ctx, api.CreateBuildRequest{Name: "ci-test", Number: "11", Status: "success", Artifacts: []api.BuildArtifactReference{{RepositoryID: r.ID, Path: "ci/output"}}})
	mustOperations(t, err)
	_, err = c.CreateBuild(ctx, api.CreateBuildRequest{Name: "ci-test", Number: "12", Status: "success", Artifacts: []api.BuildArtifactReference{{RepositoryID: r.ID, Path: "private/copy"}}, Dependencies: []api.BuildDependency{{RepositoryID: &r.ID, Path: "ci/output"}}})
	mustOperations(t, err)
	user, err := c.CreateUser(ctx, api.CreateUserRequest{Username: "impact-user", Password: "impact-user-pwd", Role: "member"})
	mustOperations(t, err)
	login, err := c.Login(ctx, api.LoginRequest{Username: user.Username, Password: "impact-user-pwd"})
	mustOperations(t, err)
	member := client.New(c.BaseURL, login.Token)
	input := &client.GetAssetDeleteImpactParams{Path: new("ci/output")}
	_, err = member.GetAssetDeleteImpact(ctx, r.ID, input)
	expectArkaStatus(t, err, 403)
	_, err = member.CheckProxyUpstream(ctx, r.ID)
	expectArkaStatus(t, err, 403)
	_, err = c.UpsertRepositoryGrant(ctx, r.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "write", PathPrefix: "ci/"})
	mustOperations(t, err)
	page, err := member.GetAssetDeleteImpact(ctx, r.ID, input)
	mustOperations(t, err)
	if page.Detailed || page.SharedRepositories != 0 || page.SharedPaths != 0 || len(page.SharedRepositoryNames) != 0 || page.Total != 0 || len(page.RelatedPaths) != 0 || len(page.Items) != 0 {
		t.Fatal(page)
	}
	page, err = c.GetAssetDeleteImpact(ctx, r.ID, input)
	mustOperations(t, err)
	if page.SharedRepositories != 1 || page.SharedPaths != 1 || len(page.SharedRepositoryNames) != 1 || page.SharedRepositoryNames[0] != other.Name {
		t.Fatal(page)
	}
	if !page.Detailed || page.Total != 2 || page.OtherPaths != 1 || page.Items[0].Kind != "dependency" || page.Items[1].Kind != "output" {
		t.Fatal(page)
	}
	del := &client.DeleteRepositoryAssetParams{Path: page.Path, ExpectedSha256: &page.SHA256}
	if f.put(t, r.Name, page.Path, []byte("updated"), "text/plain") != 201 {
		t.Fatal("replace")
	}
	expectArkaStatus(t, c.DeleteRepositoryAsset(ctx, r.ID, del), 409)
	fresh, err := c.GetAssetDeleteImpact(ctx, r.ID, input)
	mustOperations(t, err)
	if fresh.Total != 0 || fresh.OtherPaths != 0 || fresh.SHA256 == page.SHA256 {
		t.Fatal(fresh)
	}
	del.ExpectedSha256 = &fresh.SHA256
	mustOperations(t, member.DeleteRepositoryAsset(ctx, r.ID, del))
	expectArkaStatus(t, c.DeleteRepositoryAsset(ctx, r.ID, del), 409)
}
