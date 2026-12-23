package e2e

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveRetentionFileProtection(t *testing.T) {
	f := newOperationsFixture(t)
	ctx, c := f.ctx, f.auth
	repo := func(name string) api.Repository {
		r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Type: "hosted", Name: name, Format: "raw", WritePolicy: "allow"})
		mustOperations(t, err)
		return r
	}
	a, b := repo("protect-source"), repo("protect-target")
	put := func(name, data string) {
		t.Helper()
		if code := f.put(t, a.Name, name, []byte(data), "text/plain"); code != 201 {
			t.Fatal(code)
		}
	}
	for _, name := range []string{"dist/app", "dist/old", "release/v1", "tmp", "tmp2"} {
		put(name, name)
	}
	cfg := api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, MinSizeBytes: 1}
	saved, err := c.UpsertRepositoryRetention(ctx, a.ID, cfg)
	mustOperations(t, err)
	target, err := c.UpsertRepositoryRetention(ctx, b.ID, cfg)
	mustOperations(t, err)
	explain := func(repo, path, reason string) api.RetentionExplanation {
		t.Helper()
		out, err := c.ExplainRetention(ctx, repo, &client.ExplainRetentionParams{Path: path})
		mustOperations(t, err)
		if out.Reason != reason {
			t.Fatalf("%s expected %s, got %+v", path, reason, out)
		}
		return out
	}
	preview := func(repo string) api.RetentionRunResult {
		t.Helper()
		res, err := c.RunRepositoryRetention(ctx, repo, api.RetentionRunRequest{DryRun: true})
		mustOperations(t, err)
		return res
	}
	if !saved.FileProtectionSupported || saved.BuildProtection != "off" {
		t.Fatal(saved)
	}
	pre := preview(a.ID)
	config := api.SetRetentionProtectionRequest{ExpectedUpdatedAt: saved.UpdatedAt, BuildProtection: "all", ProtectedPrefix: "release/"}
	_, err = c.SetRetentionProtection(ctx, a.ID, api.SetRetentionProtectionRequest{ExpectedUpdatedAt: saved.UpdatedAt, BuildProtection: "all", ProtectedPrefix: "../"})
	expectArkaStatus(t, err, 400)
	_, err = c.SetRetentionProtection(ctx, a.ID, config)
	mustOperations(t, err)
	_, err = c.SetRetentionProtection(ctx, a.ID, config)
	expectArkaStatus(t, err, 409)
	_, err = c.RunRepositoryRetention(ctx, a.ID, api.RetentionRunRequest{PlanID: pre.PlanID})
	expectArkaStatus(t, err, 409)
	_, err = c.SetRetentionProtection(ctx, b.ID, api.SetRetentionProtectionRequest{ExpectedUpdatedAt: target.UpdatedAt, BuildProtection: "promoted"})
	mustOperations(t, err)
	old := preview(a.ID)
	if old.GuardedFiles != 1 || old.DeletedAssets != 4 {
		t.Fatal(old)
	}
	build, err := c.CreateBuild(ctx, api.CreateBuildRequest{Name: "app", Number: "17", Status: "success", Artifacts: []api.BuildArtifactReference{{RepositoryID: a.ID, Path: "dist/app"}, {RepositoryID: a.ID, Path: "dist/old"}}})
	mustOperations(t, err)
	_, err = c.RunRepositoryRetention(ctx, a.ID, api.RetentionRunRequest{PlanID: old.PlanID})
	expectArkaStatus(t, err, 409)
	explain(a.ID, "dist/app", "build")
	explain(a.ID, "release/v1", "release")
	explain(a.ID, "tmp", "candidate")
	promo, err := c.PromoteBuild(ctx, build.ID, api.PromoteBuildRequest{SourceRepositoryID: a.ID, TargetRepositoryID: b.ID, EnforcePolicyGate: new(false)})
	mustOperations(t, err)
	if promo.Status != "completed" {
		t.Fatal(promo)
	}
	explain(a.ID, "dist/app", "promoted")
	explain(b.ID, "dist/app", "promoted")
	if got := preview(b.ID); got.DeletedAssets != 0 || got.GuardedFiles != 2 {
		t.Fatal(got)
	}
	put("dist/old", "different")
	explain(a.ID, "dist/old", "candidate")
	draft, err := c.RunRepositoryRetention(ctx, a.ID, api.RetentionRunRequest{DryRun: true, Draft: &cfg})
	mustOperations(t, err)
	if draft.DeletedAssets != 3 || draft.GuardedFiles != 2 || draft.PlanID != "" {
		t.Fatal(draft)
	}
	job, err := c.EnqueueJob(ctx, api.EnqueueJobRequest{Kind: "retention_run", RepoID: a.ID, DryRun: true})
	mustOperations(t, err)
	worker := jobs.NewWorker(jobs.Options{Store: f.db, Maintenance: f.retention, Repositories: f.kernel, Webhooks: f.dispatch, ReplicaID: "guard", Concurrency: 1, PollInterval: 20 * time.Millisecond, LeaseTTL: 5 * time.Second})
	worker.Start()
	t.Cleanup(func() {
		drain, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mustOperations(t, worker.Shutdown(drain))
	})
	done := f.awaitJob(t, job.ID, func(v api.AsyncJob) bool { return v.Status == "succeeded" || v.Status == "dead_letter" })
	if p := done.RetentionPreview; p == nil || p.GuardedFiles != 2 || p.CandidateCount != 3 {
		t.Fatalf("%+v %s", done, done.Result)
	}
	plan := preview(a.ID)
	if !slices.Equal(plan.DeletedPaths, draft.DeletedPaths) {
		t.Fatal(plan)
	}
	receipt, err := c.RunRepositoryRetention(ctx, a.ID, api.RetentionRunRequest{PlanID: plan.PlanID})
	mustOperations(t, err)
	if receipt.GuardedFiles != 2 || receipt.DeletedAssets != 3 {
		t.Fatal(receipt)
	}
	explain(a.ID, "dist/app", "promoted")
	explain(a.ID, "release/v1", "release")
	_, err = c.ExplainRetention(ctx, a.ID, &client.ExplainRetentionParams{Path: "tmp"})
	expectArkaStatus(t, err, 404)
	current, err := c.GetRepositoryRetention(ctx, a.ID)
	mustOperations(t, err)
	cfg.ExpectedUpdatedAt = &current.UpdatedAt
	cfg.ManualOnly = false
	automatic, err := c.UpsertRepositoryRetention(ctx, a.ID, cfg)
	mustOperations(t, err)
	if automatic.BuildProtection != "all" || automatic.ProtectedPrefix != "release/" {
		t.Fatal(automatic)
	}
	_, err = c.SetRetentionProtection(ctx, a.ID, api.SetRetentionProtectionRequest{ExpectedUpdatedAt: automatic.UpdatedAt, BuildProtection: "off"})
	expectArkaStatus(t, err, 409)
	put("ci/delete-me", "purge")
	id, err := domain.ParseRepoID(a.ID)
	mustOperations(t, err)
	scheduled, err := f.retention.RunScheduled(ctx, domain.Principal{Authenticated: true, Role: domain.RoleAdmin, Username: "system"}, domain.AsyncJob{ID: domain.NewAsyncJobID(), RepoID: &id, CreatedBy: "system", CreatedAt: time.Now(), Kind: domain.JobKindRetentionRun}, automatic.UpdatedAt)
	mustOperations(t, err)
	if scheduled.GuardedFiles != 2 || !slices.Equal(scheduled.DeletedPaths, []string{"ci/delete-me"}) {
		t.Fatal(scheduled)
	}
	mustOperations(t, c.DeleteBuild(ctx, build.ID))
	explain(b.ID, "dist/app", "candidate")
	explain(a.ID, "release/v1", "release")
}

func TestLiveRetentionExplainOverlap(t *testing.T) {
	f := newOperationsFixture(t)
	ctx, c := f.ctx, f.auth
	repo, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Type: "hosted", Name: "explain", Format: "raw"})
	mustOperations(t, err)
	for _, path := range []string{"ci/old", "ci/new", "ci/fixed/file", "release/latest"} {
		if f.put(t, repo.Name, path, []byte("sample"), "text/plain") != 201 {
			t.Fatal(path)
		}
	}
	bind := func(name, prefix string, n int) {
		d, err := c.PublishRetentionDefinition(ctx, api.PublishRetentionDefinitionRequest{Name: name + repo.ID, PathPrefix: prefix, AllPaths: prefix == "", KeepLatest: n, ProtectOnly: n == 0})
		mustOperations(t, err)
		mustOperations(t, c.ChangeRetentionBindings(ctx, d.ID, api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: []string{repo.ID}}))
	}
	bind("scope", "ci/", 1)
	bind("global", "", 1)
	bind("pin", "ci/fixed/", 0)
	for path, want := range map[string]string{"ci/old": "candidate", "ci/new": "latest", "ci/fixed/file": "protected"} {
		got, err := c.ExplainRetention(ctx, repo.ID, &client.ExplainRetentionParams{Path: path})
		mustOperations(t, err)
		if got.Reason != want || len(got.Conditions) != 2 || len(got.Matches) != 2 || want == "latest" && !slices.Equal(got.KeptBy, []string{"scope" + repo.ID}) || want == "protected" && !slices.Equal(got.ProtectedBy, []string{"pin" + repo.ID}) {
			t.Fatal(got)
		}
	}
	result, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
	mustOperations(t, err)
	if !slices.Equal(result.DeletedPaths, []string{"ci/old"}) {
		t.Fatal(result)
	}
	// The streaming comparison must use independent keep floors and preserve
	// the original protected path even when other rules overlap.
	policy, err := c.GetRepositoryRetention(ctx, repo.ID)
	mustOperations(t, err)
	_, err = c.SetRetentionProtection(ctx, repo.ID, api.SetRetentionProtectionRequest{ExpectedUpdatedAt: policy.UpdatedAt, BuildProtection: "all", ProtectedPrefix: "release/"})
	mustOperations(t, err)
	_, err = c.CreateBuild(ctx, api.CreateBuildRequest{Name: "ci-test", Number: "1", Status: "success", Artifacts: []api.BuildArtifactReference{{RepositoryID: repo.ID, Path: "ci/old"}}})
	mustOperations(t, err)
	for _, path := range []string{"ci/later", "ci/latest"} {
		if f.put(t, repo.Name, path, []byte("sample"), "text/plain") != 201 {
			t.Fatal(path)
		}
	}
	before, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
	mustOperations(t, err)
	d, err := c.PublishRetentionDefinition(ctx, api.PublishRetentionDefinitionRequest{Name: "other" + repo.ID, PathPrefix: "ci/", KeepLatest: 2})
	mustOperations(t, err)
	change := api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: []string{repo.ID}}
	impact, err := c.PreviewRetentionBindings(ctx, d.ID, change)
	mustOperations(t, err)
	mustOperations(t, c.ChangeRetentionBindings(ctx, d.ID, change))
	after, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
	mustOperations(t, err)
	row := impact.Items[0]
	if row.Before != before.DeletedAssets || row.After != after.DeletedAssets || row.Bytes != after.ReclaimedBytes || row.Guarded != 2 || row.Guarded != after.GuardedFiles || !slices.Equal(row.RemovedSample, []string{"ci/later"}) {
		t.Fatal(row, before, after)
	}
	anon := client.New(c.BaseURL, "")
	_, err = anon.ExplainRetention(ctx, repo.ID, &client.ExplainRetentionParams{Path: "ci/old"})
	expectArkaStatus(t, err, 401)
}

func TestLiveRetentionHolds(t *testing.T) {
	f := newOperationsFixture(t)
	ctx, c := f.ctx, f.auth
	r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "file-holds", Type: "hosted", Format: "raw", WritePolicy: "allow"})
	mustOperations(t, err)
	var targets []api.RetentionHoldTarget
	for _, path := range []string{"a", "b", "c", "d"} {
		if f.put(t, r.Name, path, []byte(path), "text/plain") != 201 {
			t.Fatal(path)
		}
		targets = append(targets, api.RetentionHoldTarget{Path: path, SHA256: sha256Hex([]byte(path))})
	}
	list := func() api.RetentionHoldList {
		page, err := c.ListRetentionHolds(ctx, r.ID, nil)
		mustOperations(t, err)
		return page
	}
	change := func(action string, days int, items ...api.RetentionHoldTarget) error {
		return c.ChangeRetentionHolds(ctx, r.ID, api.ChangeRetentionHoldsRequest{Action: action, Days: days, Targets: items})
	}
	preview := func() api.RetentionRunResult {
		res, err := c.RunRepositoryRetention(ctx, r.ID, api.RetentionRunRequest{DryRun: true})
		mustOperations(t, err)
		return res
	}
	stale := targets[1]
	stale.SHA256 = targets[0].SHA256
	expectArkaStatus(t, change("protect", 0, targets[0], stale), 409)
	expectArkaStatus(t, change("protect", 0, targets[0], targets[0]), 400)
	if list().Total != 0 {
		t.Fatal("partial change")
	}
	mustOperations(t, change("protect", 0, targets[0]))
	_, err = c.UpsertRepositoryRetention(ctx, r.ID, api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, MinSizeBytes: 1})
	mustOperations(t, err)
	old := preview()
	if old.DeletedAssets != 3 || old.GuardedFiles != 1 {
		t.Fatal(old)
	}
	mustOperations(t, change("protect", 3, targets[1], targets[2]))
	_, err = c.RunRepositoryRetention(ctx, r.ID, api.RetentionRunRequest{PlanID: old.PlanID})
	expectArkaStatus(t, err, 409)
	page := list()
	if page.Total != 3 || page.Expiring != 2 || page.Items[2].ExpiresAt != nil || page.Items[0].State != "expiring" {
		t.Fatal(page)
	}
	for _, h := range page.Items {
		for i, target := range targets {
			if h.Path == target.Path {
				targets[i] = h.RetentionHoldTarget
			}
		}
	}
	mustOperations(t, change("protect", 0, targets[1]))
	expectArkaStatus(t, change("release", 0, targets[0], targets[1]), 409)
	if list().Total != 3 {
		t.Fatal("partial release")
	}
	why, err := c.ExplainRetention(ctx, r.ID, &client.ExplainRetentionParams{Path: "a"})
	mustOperations(t, err)
	if !why.Held || why.Reason != "hold" || why.Build != "" {
		t.Fatal(why)
	}
	if f.put(t, r.Name, "b", []byte("new"), "text/plain") != 201 {
		t.Fatal("replace")
	}
	_, err = f.db.Pool().Exec(ctx, `UPDATE retention_holds SET expires_at=now()-interval '1 minute' WHERE repo_id=$1 AND path='c'`, r.ID)
	mustOperations(t, err)
	page = list()
	if page.Expiring != 0 || !slices.ContainsFunc(page.Items, func(h api.RetentionHold) bool { return h.Path == "b" && h.State == "unmatched" }) || !slices.ContainsFunc(page.Items, func(h api.RetentionHold) bool { return h.Path == "c" && h.State == "expired" }) {
		t.Fatal(page)
	}
	result := preview()
	if result.GuardedFiles != 1 || result.DeletedAssets != 3 || slices.Contains(result.DeletedPaths, "a") {
		t.Fatal(result)
	}
	_, err = f.db.Pool().Exec(ctx, `UPDATE retention_run_plans SET result='{"DeletedAssets":3}' WHERE id=$1`, result.PlanID)
	if err == nil {
		t.Fatal("old worker accepted")
	}
	live, err := c.RunRepositoryRetention(ctx, r.ID, api.RetentionRunRequest{PlanID: result.PlanID})
	mustOperations(t, err)
	if live.DeletedAssets != 3 {
		t.Fatal(live)
	}
	mustOperations(t, change("release", 0, targets[0]))
	if preview().DeletedAssets != 1 {
		t.Fatal("hold did not release")
	}
}
