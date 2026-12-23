package e2e

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveCombinedCleanup(t *testing.T) {
	f := newV10Fixture(t, "arka-r12-cleanup", raw.New(), oci.New())
	svc := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
	svc.SetLocker(f.store)
	svc.SetSemanticRuntime(f.kernel)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.store, Retention: svc}).Handler())
	t.Cleanup(server.Close)
	user, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: "r12-admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	cli := client.New(server.URL, token)
	request := func(method, path, ct string, body []byte, expected int) http.Header {
		t.Helper()
		req, err := http.NewRequestWithContext(f.ctx, method, server.URL+path, bytes.NewReader(body))
		mustV10(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		res, err := server.Client().Do(req)
		mustV10(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		mustV10(t, err)
		if res.StatusCode != expected {
			t.Fatalf("%s %s: want %d, got %d: %s", method, path, expected, res.StatusCode, data)
		}
		return res.Header
	}
	t.Run("named references are exact and deletion is atomic", func(t *testing.T) {
		repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "images", Format: "oci", Type: "hosted"})
		mustV10(t, err)
		const media = "application/vnd.oci.image.manifest.v1+json"
		data := []byte(`{"schemaVersion":2}`)
		newData := []byte(`{"schemaVersion":2,"annotations":{"fixture":"moved"}}`)
		f.cleanupBlobs(t, data, newData)
		prefix := "/v2/images/team/app/manifests/"
		other := "/v2/images/team/sibling/manifests/"
		for _, path := range []string{prefix + "ci-one", prefix + "ci-two", prefix + "stable", other + "ci-one"} {
			request(http.MethodPut, path, media, data, http.StatusCreated)
		}
		digest := request(http.MethodHead, prefix+"ci-one", "", nil, http.StatusOK).Get("Docker-Content-Digest")
		if digest != "sha256:"+sha256Hex(data) {
			t.Fatalf("HEAD returned %q", digest)
		}
		impact, err := cli.GetAssetDeleteImpact(f.ctx, repo.ID, &client.GetAssetDeleteImpactParams{Subject: new("team/app"), Name: new("ci-one")})
		mustV10(t, err)
		if impact.NamedReferences != 3 || impact.SHA256 != sha256Hex(data) {
			t.Fatal(impact)
		}
		body := api.DeleteRepositoryNamedReferencesRequest{Subject: "team/app", Items: []api.NamedReferenceVersion{{Name: "ci-one", Digest: digest}, {Name: "ci-two", Digest: digest}}}
		request(http.MethodPut, prefix+"ci-two", media, newData, http.StatusCreated)
		expectArkaStatus(t, cli.DeleteRepositoryNamedReferences(f.ctx, repo.ID, body), http.StatusConflict)
		request(http.MethodGet, prefix+"ci-one", "", nil, http.StatusOK)
		request(http.MethodGet, prefix+"ci-two", "", nil, http.StatusOK)
		stale := body.Items[0]
		body.Items[0] = api.NamedReferenceVersion{Name: digest, Digest: digest}
		err = cli.DeleteRepositoryNamedReferences(f.ctx, repo.ID, body)
		expectArkaStatus(t, err, http.StatusBadRequest)
		body.Items[0] = stale
		body.Items[1].Digest = "sha256:" + sha256Hex(newData)
		mustV10(t, cli.DeleteRepositoryNamedReferences(f.ctx, repo.ID, body))
		for _, tag := range []string{"ci-one", "ci-two"} {
			request(http.MethodHead, prefix+tag, "", nil, http.StatusNotFound)
		}
		for _, path := range []string{prefix + "stable", prefix + digest, other + "ci-one"} {
			request(http.MethodGet, path, "", nil, http.StatusOK)
		}
		invalid := []api.RetentionRule{{IdleDays: 60}}
		_, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{Rules: &invalid})
		expectArkaStatus(t, err, http.StatusBadRequest)
	})
	t.Run("rule groups and protection plus real download telemetry", func(t *testing.T) {
		repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "logs", Format: "raw", Type: "hosted"})
		mustV10(t, err)
		id, err := domain.ParseRepoID(repo.ID)
		mustV10(t, err)
		data := []byte("cleanup fixture " + f.namespace)
		f.cleanupBlobs(t, data)
		for _, path := range []string{"a/expired.log", "a/other.txt", "b/idle.txt", "b/unknown.txt", "b/known-live.txt", "b/protect.txt", "outside.log"} {
			mustV10(t, cli.UploadAsset(f.ctx, repo.Name, path, bytes.NewReader(data), ""))
		}
		_, err = f.store.Pool().Exec(f.ctx, `UPDATE assets SET updated_at=now()-interval '90 days',
      last_downloaded_at=CASE WHEN path IN ('b/idle.txt','b/protect.txt') THEN now()-interval '70 days' END
      WHERE repo_id=$1`, id)
		mustV10(t, err)
		mustV10(t, cli.DownloadAsset(f.ctx, repo.Name, "b/known-live.txt", io.Discard))
		current, err := f.store.GetAssetByPath(f.ctx, id, "b/known-live.txt")
		mustV10(t, err)
		if current.LastDownloadedAt == nil || time.Since(*current.LastDownloadedAt) > time.Minute {
			t.Fatalf("successful raw GET did not record recent activity: %+v", current.LastDownloadedAt)
		}
		rules := []api.RetentionRule{{PathPrefix: "b/", IncludeRegex: `[.]txt$`, IdleDays: 60}}
		settings := api.UpsertRetentionPolicyRequest{Rules: &rules, PathPrefix: "a/", IncludeRegex: `[.]log$`, MaxAgeDays: 30, ExcludeRegex: `protect[.]txt$`}
		saved, err := cli.UpsertRepositoryRetention(f.ctx, repo.ID, settings)
		mustV10(t, err)
		if saved.Enabled || !reflect.DeepEqual(saved.Rules, rules) {
			t.Fatalf("saved %+v", saved)
		}
		_, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, IncludeRegex: ".*"})
		expectArkaStatus(t, err, http.StatusConflict)
		plan, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		reasons := map[string][]int{}
		for _, c := range plan.Candidates {
			reasons[c.Path] = c.RuleGroups
		}
		if !reflect.DeepEqual(reasons, map[string][]int{"a/expired.log": {1}, "b/idle.txt": {2}}) || plan.DeletedAssets != 2 {
			t.Fatalf("wrong plan: %+v", plan)
		}
		_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{})
		expectArkaStatus(t, err, http.StatusConflict)
		settings.Enabled = true
		saved, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, settings)
		mustV10(t, err)
		if !saved.Enabled {
			t.Fatal("current binary lost enabled state")
		}
		var legacyEnabled bool
		mustV10(t, f.store.Pool().QueryRow(f.ctx, "SELECT enabled FROM retention_policies WHERE repo_id=$1", id).Scan(&legacyEnabled))
		if legacyEnabled {
			t.Fatal("old binaries must not run the combined policy")
		}
		plan, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		// A download after the forecast invalidates the entire confirmation.
		mustV10(t, cli.DownloadAsset(f.ctx, repo.Name, "b/idle.txt", io.Discard))
		_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{PlanID: plan.PlanID})
		expectArkaStatus(t, err, http.StatusConflict)
		fresh, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		live, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{PlanID: fresh.PlanID})
		mustV10(t, err)
		if strings.Join(live.DeletedPaths, ",") != "a/expired.log" {
			t.Fatalf("live run ignored new activity: %+v", live)
		}
		for _, path := range []string{"a/other.txt", "b/idle.txt", "b/unknown.txt", "b/known-live.txt", "b/protect.txt", "outside.log"} {
			mustV10(t, cli.DownloadAsset(f.ctx, repo.Name, path, io.Discard))
		}
		empty := []api.RetentionRule{}
		settings.Rules, settings.Enabled = &empty, false
		cleared, err := cli.UpsertRepositoryRetention(f.ctx, repo.ID, settings)
		mustV10(t, err)
		if len(cleared.Rules) > 0 || cleared.Enabled {
			t.Fatalf("could not clear group safely: %+v", cleared)
		}
	})
}
