package e2e

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveRetentionPlanConfirmation(t *testing.T) {
	f := newV10Fixture(t, "arka-retention-plans", raw.New())
	service := func() *retention.Service {
		svc := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
		svc.SetSemanticRuntime(f.kernel)
		svc.SetLocker(f.store)
		return svc
	}
	start := func() string {
		server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.store, Retention: service(), Operations: f.store}).Handler())
		t.Cleanup(server.Close)
		return server.URL
	}
	server := start()
	admin := func(name string) *client.Client {
		u, err := f.store.CreateUser(f.ctx, domain.User{ID: domain.NewUserID(), Username: name, Role: domain.RoleAdmin})
		mustV10(t, err)
		token, _, err := f.auth.IssueSessionToken(u)
		mustV10(t, err)
		return client.New(server, token)
	}
	cli, other := admin("planner"), admin("other-admin")
	repo, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "preview", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	put := func(path, content string) {
		data := []byte(f.namespace + content)
		f.cleanupBlobs(t, data)
		mustV10(t, cli.UploadAsset(f.ctx, repo.Name, path, bytes.NewReader(data), ""))
	}
	put("ci/one", "first")
	rule := api.UpsertRetentionPolicyRequest{Enabled: true, PathPrefix: "ci/", MinSizeBytes: 1}
	draft, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true, Draft: &rule})
	mustV10(t, err)
	if draft.PlanID != "" || draft.DeletedAssets != 1 {
		t.Fatal(draft)
	}
	_, err = cli.GetRepositoryRetention(f.ctx, repo.ID)
	expectArkaStatus(t, err, 404)
	_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{Draft: &rule})
	expectArkaStatus(t, err, 400)
	extra := []api.RetentionRule{{PathPrefix: "ci/"}}
	for _, invalid := range []api.UpsertRetentionPolicyRequest{{PathPrefix: "ci/"}, {Rules: &extra}} {
		_, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, invalid)
		expectArkaStatus(t, err, 400)
		_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true, Draft: &invalid})
		expectArkaStatus(t, err, 400)
	}
	saved, err := cli.UpsertRepositoryRetention(f.ctx, repo.ID, rule)
	mustV10(t, err)
	preview := func() api.RetentionRunRequest {
		got, err := cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if got.PlanID == "" || got.ExpiresAt == nil || got.DeletedAssets == 0 {
			t.Fatalf("missing plan: %+v", got)
		}
		return api.RetentionRunRequest{PlanID: got.PlanID}
	}
	stale := func(req api.RetentionRunRequest) {
		t.Helper()
		_, err := cli.RunRepositoryRetention(f.ctx, repo.ID, req)
		expectArkaStatus(t, err, 409)
		if _, err := f.store.GetAssetByPath(f.ctx, id, "ci/one"); err != nil {
			t.Fatal(err)
		}
	}
	stale(api.RetentionRunRequest{})
	_, err = cli.EnqueueJob(f.ctx, api.EnqueueJobRequest{Kind: "retention_run", RepoID: repo.ID})
	expectArkaStatus(t, err, 409)
	denials, err := cli.ListAuditEvents(f.ctx, &client.ListAuditEventsParams{Action: new("retention.run.unconfirmed")})
	mustV10(t, err)
	if denials.Total != 2 || len(denials.Items) != 2 {
		t.Fatalf("missing retention rejection evidence: %+v", denials)
	}
	sources := map[string]bool{}
	for _, event := range denials.Items {
		if event.Outcome != "denied" || event.ResourceID != repo.ID || event.Actor != "planner" || event.RequestID == "" {
			t.Fatal(event)
		}
		var detail map[string]string
		mustV10(t, json.Unmarshal(event.Detail, &detail))
		if len(detail) != 1 {
			t.Fatal("unexpected fields in denial audit", detail)
		}
		sources[detail["operation"]] = true
	}
	if !sources["run"] || !sources["enqueue"] {
		t.Fatal(sources)
	}
	req := preview()
	_, err = other.RunRepositoryRetention(f.ctx, repo.ID, req)
	expectArkaStatus(t, err, 409)
	_, err = cli.RunRepositoryRetention(f.ctx, domain.NewRepoID().String(), req)
	expectArkaStatus(t, err, 409)
	// Simulate losing the role after preview, including a request whose
	// middleware already resolved the original principal before revocation.
	oldAdmin, err := f.store.GetUserByUsername(f.ctx, "planner")
	mustV10(t, err)
	planID, err := domain.ParseRetentionPlanID(req.PlanID)
	mustV10(t, err)
	_, err = f.store.Pool().Exec(f.ctx, "UPDATE users SET role='member' WHERE id=$1", oldAdmin.ID)
	mustV10(t, err)
	_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, req)
	expectArkaStatus(t, err, 403)
	_, err = service().Execute(f.ctx, domain.Principal{UserID: oldAdmin.ID, Role: domain.RoleAdmin, Authenticated: true}, id, planID)
	if !domain.IsCode(err, domain.ErrCodeForbidden) {
		t.Fatalf("revoked actor: %v", err)
	}
	_, err = f.store.Pool().Exec(f.ctx, "UPDATE users SET role='admin' WHERE id=$1", oldAdmin.ID)
	mustV10(t, err)
	put("ci/two", "second")
	stale(req)
	req = preview()
	put("ci/one", "replaced")
	stale(req)
	req = preview()
	rule.ExpectedUpdatedAt = &saved.UpdatedAt
	latest, err := cli.UpsertRepositoryRetention(f.ctx, repo.ID, rule)
	mustV10(t, err)
	stale(req)
	_, err = cli.UpsertRepositoryRetention(f.ctx, repo.ID, rule)
	expectArkaStatus(t, err, 409)
	_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, api.RetentionRunRequest{DryRun: true, ExpectedUpdatedAt: &saved.UpdatedAt})
	expectArkaStatus(t, err, 409)
	req = preview()
	_, err = f.store.Pool().Exec(f.ctx, "UPDATE retention_run_plans SET expires_at=now()-interval '1 second' WHERE id=$1", req.PlanID)
	mustV10(t, err)
	stale(req)
	req = preview()
	peer := client.New(start(), cli.Token)
	result, err := peer.RunRepositoryRetention(f.ctx, repo.ID, req)
	mustV10(t, err)
	if result.DryRun || result.DeletedAssets != 2 || result.PlanID != req.PlanID {
		t.Fatal(result)
	}
	put("ci/one", "new-after-completion")
	replay, err := cli.RunRepositoryRetention(f.ctx, repo.ID, req)
	mustV10(t, err)
	if !reflect.DeepEqual(result, replay) {
		t.Fatalf("lost receipt on retry: %+v != %+v", result, replay)
	}
	if _, err := f.store.GetAssetByPath(f.ctx, id, "ci/one"); err != nil {
		t.Fatal(err)
	}

	queued, err := f.store.EnqueueAsyncJob(f.ctx, domain.AsyncJob{RepoID: &id, Kind: domain.JobKindRetentionRun, RunAfter: time.Now().Add(time.Hour)})
	mustV10(t, err)
	_, err = f.store.CancelAsyncJob(f.ctx, queued.ID)
	mustV10(t, err)
	_, err = cli.RetryJob(f.ctx, queued.ID.String())
	expectArkaStatus(t, err, 409)

	job := domain.AsyncJob{ID: domain.NewAsyncJobID(), RepoID: &id, CreatedBy: "system", CreatedAt: time.Now(), Kind: domain.JobKindRetentionRun}
	actor := domain.Principal{Authenticated: true, Role: domain.RoleAdmin, Username: "system"}
	_, err = service().RunScheduled(f.ctx, actor, job, saved.UpdatedAt)
	if !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("stale job: %v", err)
	}
	scheduled, err := service().RunScheduled(f.ctx, actor, job, latest.UpdatedAt)
	mustV10(t, err)
	if scheduled.DeletedAssets != 1 {
		t.Fatal(scheduled)
	}
	put("ci/one", "after-job")
	_, err = service().RunScheduled(f.ctx, actor, job, latest.UpdatedAt)
	mustV10(t, err)
	if _, err := f.store.GetAssetByPath(f.ctx, id, "ci/one"); err != nil {
		t.Fatal(err)
	}

	rules := []api.RetentionRule{{PathPrefix: "logs/", MaxAgeDays: 15}}
	rule.ExpectedUpdatedAt = &latest.UpdatedAt
	rule.ManualOnly = true
	rule.Rules = &rules
	manual, err := cli.UpsertRepositoryRetention(f.ctx, repo.ID, rule)
	mustV10(t, err)
	if !manual.Enabled || !manual.ManualOnly {
		t.Fatal(manual)
	}
	var legacy bool
	mustV10(t, f.store.Pool().QueryRow(f.ctx, "SELECT enabled OR (combined_rules->>'enabled')::boolean FROM retention_policies WHERE repo_id=$1", id).Scan(&legacy))
	if legacy {
		t.Fatal("manual mode left automatic cleanup enabled for older schedulers")
	}
	job.ID = domain.NewAsyncJobID()
	_, err = service().RunScheduled(f.ctx, actor, job, manual.UpdatedAt)
	if !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("manual policy scheduled: %v", err)
	}
	req = preview()
	_, err = cli.RunRepositoryRetention(f.ctx, repo.ID, req)
	mustV10(t, err)
}
