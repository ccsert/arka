package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePagedRetentionPreview(t *testing.T) {
	f := newOperationsFixture(t)
	ctx := f.ctx
	repo, err := f.auth.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "async-preview", Type: "hosted", Format: "raw"})
	mustOperations(t, err)
	if status := f.put(t, repo.Name, "keep/readme", []byte("sample"), "text/plain"); status != 201 {
		t.Fatal(status)
	}
	_, err = f.db.Pool().Exec(ctx, `INSERT INTO assets(id,repo_id,blob_id,path,content_type,size_bytes,sha256,sha1,md5,updated_at,created_at)
 SELECT gen_random_uuid(),repo_id,blob_id,'ci/'||lpad(n::text,5,'0')||'.log',content_type,size_bytes,sha256,sha1,md5,
 now()-interval '2 days',now()-interval '3 days' FROM assets CROSS JOIN generate_series(1,1100) n
 WHERE repo_id=$1 AND path='keep/readme'`, repo.ID)
	mustOperations(t, err)
	rules := []api.RetentionRule{{PathPrefix: "ci/", MinSizeBytes: 1}}
	cfg := api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, KeepLastVersions: 3, PathPrefix: "ci/", ExcludeRegex: "00007", Rules: &rules}
	saved, err := f.auth.UpsertRepositoryRetention(ctx, repo.ID, cfg)
	mustOperations(t, err)
	sync, err := f.auth.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
	mustOperations(t, err)
	if sync.DeletedAssets != 1096 {
		t.Fatal(sync.DeletedAssets)
	}
	req := api.EnqueueJobRequest{RepoID: repo.ID, Kind: "retention_run", DryRun: true, ExpectedUpdatedAt: &saved.UpdatedAt, MaxAttempts: 1}
	job, err := f.auth.EnqueueJob(ctx, req)
	mustOperations(t, err)
	_, err = f.auth.ListRetentionPreviewItems(ctx, job.ID, nil)
	expectArkaStatus(t, err, 409)
	var claim domain.AsyncJob
	for {
		j, ok, err := f.db.ClaimNextAsyncJob(ctx, "test-preview", time.Minute)
		mustOperations(t, err)
		if !ok {
			t.Fatal("preview job missing")
		}
		if j.ID.String() == job.ID {
			claim = j
			break
		}
		mustOperations(t, f.db.CompleteAsyncJob(spi.JobLeaseContext(ctx, j), j.ID, nil))
	}
	lease := spi.JobLeaseContext(ctx, claim)
	progress := spi.RetentionPreviewProgress{DryRun: true, RepoID: *claim.RepoID, Stage: "scanning", Scanned: 100, DeletedAssets: 1}
	mustOperations(t, f.db.WritePreviewBatch(lease, claim.ID, progress, []spi.RetentionPreviewItem{{Candidate: domain.RetentionCandidate{Path: "partial"}}}, true))
	running, err := f.auth.GetJob(ctx, job.ID)
	mustOperations(t, err)
	if running.RetentionPreview == nil || running.RetentionPreview.Scanned != 100 {
		t.Fatal(running)
	}
	_, err = f.auth.CancelJob(ctx, job.ID)
	mustOperations(t, err)
	if err = f.db.WritePreviewBatch(lease, claim.ID, progress, nil, false); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatal("canceled attempt wrote progress", err)
	}
	_, err = f.auth.ListRetentionPreviewItems(ctx, job.ID, nil)
	expectArkaStatus(t, err, 409)
	_, err = f.auth.RetryJob(ctx, job.ID)
	mustOperations(t, err)
	worker := jobs.NewWorker(jobs.Options{Store: f.db, Maintenance: f.retention, Repositories: f.kernel, Webhooks: f.dispatch, ReplicaID: "async-preview", Concurrency: 2, PollInterval: 20 * time.Millisecond, LeaseTTL: 5 * time.Second})
	worker.Start()
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mustOperations(t, worker.Shutdown(c))
	})
	wait := func(id string) api.AsyncJob {
		done := f.awaitJob(t, id, func(j api.AsyncJob) bool { return j.Status == "succeeded" || j.Status == "dead_letter" })
		if done.Status != "succeeded" || done.RetentionPreview == nil {
			t.Fatalf("preview failed: %+v %s", done, done.Result)
		}
		return done
	}
	done := wait(job.ID)
	p := done.RetentionPreview
	if p.Stage != "completed" || p.Scanned != 1101 || p.CandidateCount != sync.DeletedAssets || p.LogicalBytes != sync.ReclaimedBytes || p.EvaluatedCount != sync.EvaluatedCount || p.ExpiresAt == nil || !bytes.Contains(done.Result, []byte("pathsTruncated")) || bytes.Contains(done.Result, []byte("ci/01100.log")) {
		t.Fatalf("%+v %s", p, done.Result)
	}
	for offset := 0; offset < len(sync.Candidates); offset += 137 {
		page, err := f.auth.ListRetentionPreviewItems(ctx, job.ID, &client.ListRetentionPreviewItemsParams{Offset: &offset, Limit: new(137)})
		mustOperations(t, err)
		if page.Total != sync.DeletedAssets || len(page.Items) != min(137, len(sync.Candidates)-offset) {
			t.Fatal(page.Total, len(page.Items))
		}
		for i, item := range page.Items {
			expected := sync.Candidates[offset+i]
			if item.Path != expected.Path || item.SizeBytes != 6 || !slices.Equal(item.RuleGroups, expected.RuleGroups) || item.Derived != expected.Derived {
				t.Fatal(i, item, expected)
			}
		}
	}
	cmd := cli.NewRootCmd()
	var export bytes.Buffer
	cmd.SetOut(&export)
	cmd.SetArgs([]string{"--url", f.auth.BaseURL, "--token", f.auth.Token, "jobs", "export-preview", job.ID, "--json"})
	mustOperations(t, cmd.ExecuteContext(ctx))
	var full api.RetentionPreviewPage
	mustOperations(t, json.Unmarshal(export.Bytes(), &full))
	if full.Total != sync.DeletedAssets || len(full.Items) != len(sync.Candidates) || full.Items[len(full.Items)-1].Path != sync.Candidates[len(sync.Candidates)-1].Path {
		t.Fatal("incomplete CLI export")
	}
	anon := client.New(f.auth.BaseURL, "")
	_, err = anon.ListRetentionPreviewItems(ctx, job.ID, nil)
	expectArkaStatus(t, err, http.StatusUnauthorized)
	_, err = f.auth.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: job.ID})
	expectArkaStatus(t, err, 409)
	if n, _, err := f.db.RepositoryStats(ctx, *claim.RepoID); err != nil || n != 1101 {
		t.Fatal(n, err)
	}
	_, err = f.db.Pool().Exec(ctx, "UPDATE async_jobs SET completed_at=now()-interval '8 days' WHERE id=$1", job.ID)
	mustOperations(t, err)
	_, err = f.auth.ListRetentionPreviewItems(ctx, job.ID, nil)
	expectArkaStatus(t, err, 404)
	mustOperations(t, f.db.PruneRetentionPreviews(ctx))
	var count int
	mustOperations(t, f.db.Pool().QueryRow(ctx, "SELECT count(*) FROM retention_preview_items WHERE job_id=$1", job.ID).Scan(&count))
	if count != 0 {
		t.Fatal(count)
	}
	cfg.ExpectedUpdatedAt = &saved.UpdatedAt
	cfg.Enabled = false
	cfg.ManualOnly = false
	_, err = f.auth.UpsertRepositoryRetention(ctx, repo.ID, cfg)
	mustOperations(t, err)
	_, err = f.auth.EnqueueJob(ctx, req)
	expectArkaStatus(t, err, 409)
	def, err := f.auth.PublishRetentionDefinition(ctx, api.PublishRetentionDefinitionRequest{Name: "CI-" + repo.ID, PathPrefix: "ci/", KeepLatest: 5})
	mustOperations(t, err)
	mustOperations(t, f.auth.ChangeRetentionBindings(ctx, def.ID, api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: []string{repo.ID}}))
	req.ExpectedUpdatedAt = nil
	shared, err := f.auth.EnqueueJob(ctx, req)
	mustOperations(t, err)
	if result := wait(shared.ID).RetentionPreview; result.CandidateCount != 1095 || !slices.Equal(result.Versions, []string{def.Name + " v1"}) {
		t.Fatal(result)
	}
	selected, err := f.auth.ListRetentionPreviewItems(ctx, shared.ID, nil)
	mustOperations(t, err)
	if len(selected.Items) != 50 || !slices.Equal(selected.Items[0].Policies, []string{def.Name}) {
		t.Fatal(selected)
	}

	mvn, err := f.auth.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "preview-grouped", Type: "hosted", Format: "maven"})
	mustOperations(t, err)
	if got := f.put(t, mvn.Name, "org/demo/lib/1.0/lib-1.0.jar", []byte("package"), "application/java-archive"); got != 201 {
		t.Fatal(got)
	}
	_, err = f.auth.UpsertRepositoryRetention(ctx, mvn.ID, api.UpsertRetentionPolicyRequest{MinSizeBytes: 1})
	mustOperations(t, err)
	reference, err := f.auth.RunRepositoryRetention(ctx, mvn.ID, api.RetentionRunRequest{DryRun: true})
	mustOperations(t, err)
	req.RepoID = mvn.ID
	grouped, err := f.auth.EnqueueJob(ctx, req)
	mustOperations(t, err)
	result := wait(grouped.ID).RetentionPreview
	if result.CandidateCount != reference.DeletedAssets || result.LogicalBytes != reference.ReclaimedBytes || result.Scanned == 0 {
		t.Fatal(result, reference)
	}
}
