package e2e

import (
	"bytes"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveRetentionLibrary(t *testing.T) {
	f := newV10Fixture(t, "arka-retention-library", raw.New())
	svc := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
	svc.SetSemanticRuntime(f.kernel)
	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Retention: svc, Enterprise: f.store}).Handler())
	t.Cleanup(srv.Close)
	actor := func(name string, role domain.Role) *client.Client {
		user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: name, Role: role})
		mustV10(t, err)
		token, _, err := f.auth.IssueSessionToken(user)
		mustV10(t, err)
		return client.New(srv.URL, token)
	}
	cli := actor("library-admin", domain.RoleAdmin)
	member := actor("library-member", domain.RoleMember)
	_, err := member.ListRetentionDefinitions(f.ctx)
	expectArkaStatus(t, err, 403)
	for _, invalid := range []api.PublishRetentionDefinitionRequest{
		{Name: "invalid", KeepLatest: 1}, {Name: "invalid", PathPrefix: "../", KeepLatest: 1},
		{Name: "invalid", PathPrefix: "a//b", KeepLatest: 1}, {Name: "invalid", AllPaths: true, PathPrefix: "ci/", KeepLatest: 1},
		{Name: "invalid", AllPaths: true}, {Name: "invalid", AllPaths: true, ProtectOnly: true, KeepLatest: 1},
	} {
		_, err := cli.PublishRetentionDefinition(f.ctx, invalid)
		expectArkaStatus(t, err, 400)
	}
	var targets []string
	for _, name := range []string{"library-a", "library-b", "library-c"} {
		repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: name, Format: "raw", Type: "hosted"})
		mustV10(t, err)
		targets = append(targets, repo.ID)
		data := []byte(f.namespace + name)
		f.cleanupBlobs(t, data)
		for _, path := range []string{"ci/old", "ci/new", "release/old", "release/new", "release/lts/pin", "ci-outside/old"} {
			mustV10(t, cli.UploadAsset(f.ctx, name, path, bytes.NewReader(data), ""))
		}
	}
	a, b, c := targets[0], targets[1], targets[2]
	single := api.UpsertRetentionPolicyRequest{Enabled: true, MaxAgeDays: 30}
	_, err = cli.UpsertRepositoryRetention(f.ctx, c, single)
	mustV10(t, err)
	publish := func(name, path string, keep, version int) api.RetentionDefinition {
		d, err := cli.PublishRetentionDefinition(f.ctx, api.PublishRetentionDefinitionRequest{Name: name, PathPrefix: path, KeepLatest: keep, ProtectOnly: keep == 0, PreviousVersion: version})
		mustV10(t, err)
		if d.Version != version+1 {
			t.Fatal(d)
		}
		return d
	}
	ci := publish("CI", "ci", 1, 0)
	release := publish("Release", "release/", 1, 0)
	pin := publish("LTS", "release/lts/", 0, 0)
	attach := func(d api.RetentionDefinition, ids ...string) error {
		return cli.ChangeRetentionBindings(f.ctx, d.ID, api.ChangeRetentionBindingsRequest{RepoIDs: ids, Action: "attach"})
	}
	expectArkaStatus(t, attach(ci, a, b, c), 409)
	_, err = cli.GetRepositoryRetention(f.ctx, a)
	expectArkaStatus(t, err, 404)
	_, err = member.PublishRetentionDefinition(f.ctx, api.PublishRetentionDefinitionRequest{Name: "test", PathPrefix: "a/", KeepLatest: 1})
	expectArkaStatus(t, err, 403)
	expectArkaStatus(t, member.ChangeRetentionBindings(f.ctx, ci.ID, api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: []string{a}}), 403)
	mustV10(t, attach(ci, a, b))
	mustV10(t, attach(release, a, b))
	mustV10(t, attach(pin, a, b))
	_, err = cli.UpsertRepositoryRetention(f.ctx, a, single)
	expectArkaStatus(t, err, 409)
	_, err = cli.PublishRetentionDefinition(f.ctx, api.PublishRetentionDefinitionRequest{Name: "CI", PathPrefix: "ci/", KeepLatest: 2})
	expectArkaStatus(t, err, 409)
	preview := func(id string) api.RetentionRunResult {
		res, err := cli.RunRepositoryRetention(f.ctx, id, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		slices.Sort(res.DeletedPaths)
		return res
	}
	next := publish("CI", "ci/", 2, 1)
	library, err := cli.ListRetentionDefinitions(f.ctx)
	mustV10(t, err)
	if library.Total != 4 || len(library.Items) != 4 {
		t.Fatal(library)
	}
	for _, id := range []string{a, b} {
		pol, err := cli.GetRepositoryRetention(f.ctx, id)
		mustV10(t, err)
		if !pol.ManualOnly || len(pol.Bindings) != 3 || !pol.Enabled {
			t.Fatal(pol)
		}
		result := preview(id)
		if !slices.Equal(result.DeletedPaths, []string{"ci/old", "release/old"}) || len(result.Candidates[0].Policies) != 1 {
			t.Fatal(result)
		}
	}
	old := preview(a)
	mustV10(t, cli.ChangeRetentionBindings(f.ctx, next.ID, api.ChangeRetentionBindingsRequest{RepoIDs: []string{a}, PreviousID: ci.ID, Action: "attach"}))
	_, err = cli.RunRepositoryRetention(f.ctx, a, api.RetentionRunRequest{PlanID: old.PlanID})
	expectArkaStatus(t, err, 409)
	if !slices.Equal(preview(a).DeletedPaths, []string{"release/old"}) || preview(b).DeletedAssets != 2 {
		t.Fatal("version pinning changed another repository")
	}
	overlap := publish("Other", "ci/", 1, 0)
	mustV10(t, attach(overlap, a, b))
	if preview(a).DeletedAssets != 1 {
		t.Fatal("overlapping rule defeated keep floor")
	}
	res := preview(b)
	if res.DeletedAssets != 2 {
		t.Fatal(res)
	}
	done, err := cli.RunRepositoryRetention(f.ctx, b, api.RetentionRunRequest{PlanID: res.PlanID})
	mustV10(t, err)
	if done.DeletedAssets != 2 || preview(b).DeletedAssets != 0 {
		t.Fatal(done)
	}
	for _, def := range []api.RetentionDefinition{ci, release, overlap, pin} {
		mustV10(t, cli.ChangeRetentionBindings(f.ctx, def.ID, api.ChangeRetentionBindingsRequest{RepoIDs: []string{b}, Action: "detach"}))
	}
	pol, err := cli.GetRepositoryRetention(f.ctx, b)
	mustV10(t, err)
	if pol.Enabled || len(pol.Bindings) > 0 {
		t.Fatal("last detach must not enable an old policy")
	}
}
