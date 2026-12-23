package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/spi"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveBindingImpact(t *testing.T) {
	f := newOperationsFixture(t)
	ctx, c := f.ctx, f.auth
	var ids []string
	for _, name := range []string{"impact-one", "impact-two", "impact-local"} {
		repo, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Format: "raw", Type: "hosted"})
		mustOperations(t, err)
		ids = append(ids, repo.ID)
		for _, path := range []string{"ci/1", "ci/2", "release/1", "release/2"} {
			if f.put(t, name, path, []byte(path), "text/plain") != 201 {
				t.Fatal(path)
			}
		}
	}
	_, err := c.UpsertRepositoryRetention(ctx, ids[2], api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, KeepLastVersions: 1})
	mustOperations(t, err)
	v1, err := c.PublishRetentionDefinition(ctx, api.PublishRetentionDefinitionRequest{Name: "scope-" + ids[0], KeepLatest: 1, PathPrefix: "ci/"})
	mustOperations(t, err)
	req := api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: ids}
	impact, err := c.PreviewRetentionBindings(ctx, v1.ID, req)
	mustOperations(t, err)
	if impact.Total != 3 || impact.Items[2].Status != "activeLocal" {
		t.Fatal(impact)
	}
	for _, item := range impact.Items[:2] {
		if item.Before != 0 || item.After != 1 || item.Added != 1 || item.Bytes != 4 || !slices.Equal(item.AddedSample, []string{"ci/1"}) {
			t.Fatal(item)
		}
		_, err := c.GetRepositoryRetention(ctx, item.RepoID)
		expectArkaStatus(t, err, 404)
	}
	_, err = client.New(c.BaseURL, "").PreviewRetentionBindings(ctx, v1.ID, req)
	expectArkaStatus(t, err, 401)
	req.RepoIDs = ids[:2]
	mustOperations(t, c.ChangeRetentionBindings(ctx, v1.ID, req))
	v2, err := c.PublishRetentionDefinition(ctx, api.PublishRetentionDefinitionRequest{Name: v1.Name, PreviousVersion: 1, KeepLatest: 1, PathPrefix: "release/"})
	mustOperations(t, err)
	stale, err := c.PreviewRetentionBindings(ctx, v2.ID, req)
	mustOperations(t, err)
	if stale.Items[0].Status != "stale" {
		t.Fatal(stale)
	}
	req.PreviousID = v1.ID
	raw, err := json.Marshal(req)
	mustOperations(t, err)
	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--url", c.BaseURL, "--token", c.Token, "retention", "library", "impact", v2.ID, "--data", string(raw), "--json"})
	mustOperations(t, cmd.ExecuteContext(ctx))
	mustOperations(t, json.Unmarshal(out.Bytes(), &impact))
	for _, row := range impact.Items {
		if row.Before != 1 || row.After != 1 || row.Added != 1 || row.Removed != 1 || !slices.Equal(row.AddedSample, []string{"release/1"}) || !slices.Equal(row.RemovedSample, []string{"ci/1"}) {
			t.Fatal(row)
		}
	}
	detached, err := c.PreviewRetentionBindings(ctx, v1.ID, api.ChangeRetentionBindingsRequest{Action: "detach", RepoIDs: ids[:2]})
	mustOperations(t, err)
	if detached.Items[0].After != 0 || detached.Items[0].Removed != 1 {
		t.Fatal(detached)
	}

	job, err := c.EnqueueRetentionImpact(ctx, v2.ID, req)
	mustOperations(t, err)
	if job.BindingImpact == nil || job.BindingImpact.Change.PreviousID != v1.ID || job.Kind != "retention_impact" {
		t.Fatal(job)
	}
	var claim domain.AsyncJob
	for {
		j, ok, err := f.db.ClaimNextAsyncJob(ctx, "impact-worker", time.Minute)
		mustOperations(t, err)
		if !ok {
			t.Fatal("job missing")
		}
		if j.ID.String() == job.ID {
			claim = j
			break
		}
		mustOperations(t, f.db.CompleteAsyncJob(spi.JobLeaseContext(ctx, j), j.ID, nil))
	}
	lease := spi.JobLeaseContext(ctx, claim)
	mustOperations(t, f.db.RecordImpactProgress(lease, claim.ID, 1))
	running, err := c.GetJob(ctx, job.ID)
	mustOperations(t, err)
	if running.BindingImpact == nil || running.BindingImpact.Completed != 1 || running.BindingImpact.Report != nil {
		t.Fatal(running)
	}
	_, err = c.CancelJob(ctx, job.ID)
	mustOperations(t, err)
	if err = f.db.RecordImpactProgress(lease, claim.ID, 2); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatal(err)
	}
	retried, err := c.RetryJob(ctx, job.ID)
	mustOperations(t, err)
	if retried.BindingImpact.Completed != 0 {
		t.Fatal(retried)
	}
	worker := jobs.NewWorker(jobs.Options{Store: f.db, Maintenance: f.retention, Repositories: f.kernel, Webhooks: f.dispatch, ReplicaID: "impact", Concurrency: 1, PollInterval: 20 * time.Millisecond, LeaseTTL: 5 * time.Second})
	worker.Start()
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		mustOperations(t, worker.Shutdown(stop))
	})
	done := f.awaitJob(t, job.ID, func(j api.AsyncJob) bool { return j.Status == "succeeded" || j.Status == "dead_letter" })
	batch := done.BindingImpact
	if batch == nil || batch.Report == nil || batch.Completed != 2 || batch.Report.Total != 2 || !slices.Equal(batch.Report.Items[0].AddedSample, impact.Items[0].AddedSample) {
		t.Fatal(done)
	}
	list, err := c.ListJobs(ctx, &client.ListJobsParams{Kind: new("retention_impact")})
	mustOperations(t, err)
	if len(list.Items) == 0 || list.Items[0].BindingImpact.Report != nil || list.Items[0].BindingImpact.Completed != 2 {
		t.Fatal(list)
	}
	var count int
	mustOperations(t, f.db.Pool().QueryRow(ctx, "SELECT count(*) FROM retention_run_plans WHERE repo_id=$1", ids[0]).Scan(&count))
	if count != 0 {
		t.Fatal("impact generated executable plans")
	}
	policy, err := c.GetRepositoryRetention(ctx, ids[0])
	mustOperations(t, err)
	if len(policy.Bindings) != 1 || policy.Bindings[0].ID != v1.ID {
		t.Fatal(policy)
	}
	mustOperations(t, c.ChangeRetentionBindings(ctx, v2.ID, req))
	rollback := api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: ids[:1], PreviousID: v2.ID}
	mustOperations(t, c.ChangeRetentionBindings(ctx, v1.ID, rollback))
	rollback.RepoIDs = ids[:2]
	expectArkaStatus(t, c.ChangeRetentionBindings(ctx, v1.ID, rollback), 409)
	for i, expected := range []string{v1.ID, v2.ID} {
		current, err := c.GetRepositoryRetention(ctx, ids[i])
		mustOperations(t, err)
		if current.Bindings[0].ID != expected {
			t.Fatal(current)
		}
	}
}

func TestLiveGroupedProtection(t *testing.T) {
	f := newV10Fixture(t, "arka-group-guard", maven.New(), oci.New())
	ctx := f.ctx
	service := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
	service.SetSemanticRuntime(f.kernel)
	service.SetLocker(f.store)
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Enterprise: f.store, Retention: service}).Handler())
	t.Cleanup(server.Close)
	user, err := f.store.CreateUser(ctx, domain.User{ID: domain.NewUserID(), Username: "guard-admin", Role: domain.RoleAdmin})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	c := client.New(server.URL, token)
	request := func(method, path, contentType string, data []byte, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, bytes.NewReader(data))
		mustV10(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		response, err := server.Client().Do(req)
		mustV10(t, err)
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("%s %s = %d, want %d", method, path, response.StatusCode, status)
		}
	}
	run := func(repo api.Repository, anchor, sibling, discard, latest, dependency string) {
		t.Helper()
		p, err := c.UpsertRepositoryRetention(ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, KeepLastVersions: 1})
		mustV10(t, err)
		if !p.FileProtectionSupported {
			t.Fatal(p)
		}
		_, err = c.SetRetentionProtection(ctx, repo.ID, api.SetRetentionProtectionRequest{ExpectedUpdatedAt: p.UpdatedAt, BuildProtection: "all"})
		mustV10(t, err)
		old, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if !slices.Contains(old.DeletedPaths, sibling) {
			t.Fatalf("baseline: %v", old.DeletedPaths)
		}
		detail, err := c.GetRepositoryAssetDetail(ctx, repo.ID, &client.GetRepositoryAssetDetailParams{Path: anchor})
		mustV10(t, err)
		target := api.RetentionHoldTarget{Path: anchor, SHA256: detail.Asset.SHA256}
		mustV10(t, c.ChangeRetentionHolds(ctx, repo.ID, api.ChangeRetentionHoldsRequest{Action: "protect", Targets: []api.RetentionHoldTarget{target}}))
		held, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if held.GuardedFiles < 2 || slices.Contains(held.DeletedPaths, sibling) || !slices.Contains(held.DeletedPaths, discard) {
			t.Fatal(held)
		}
		why, err := c.ExplainRetention(ctx, repo.ID, &client.ExplainRetentionParams{Path: sibling})
		mustV10(t, err)
		if !why.Held || why.Reason != "unit" || why.GuardPath != anchor || why.Build != "" {
			t.Fatal(why)
		}
		holds, err := c.ListRetentionHolds(ctx, repo.ID, nil)
		mustV10(t, err)
		mustV10(t, c.ChangeRetentionHolds(ctx, repo.ID, api.ChangeRetentionHoldsRequest{Action: "release", Targets: []api.RetentionHoldTarget{holds.Items[0].RetentionHoldTarget}}))
		old, err = c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		_, err = c.CreateBuild(ctx, api.CreateBuildRequest{Name: repo.Name, Number: "1", Status: "success", Artifacts: []api.BuildArtifactReference{{RepositoryID: repo.ID, Path: anchor}}})
		mustV10(t, err)
		_, err = c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: old.PlanID})
		expectArkaStatus(t, err, 409)
		preview, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if preview.GuardedFiles < 2 || preview.GuardedFiles != old.DeletedAssets-preview.DeletedAssets || !slices.Contains(preview.DeletedPaths, discard) || slices.Contains(preview.DeletedPaths, sibling) {
			t.Fatal(preview)
		}
		expected := map[string]string{anchor: "build", sibling: "unit", latest: "latest", discard: "candidate"}
		if dependency != "" {
			expected[dependency] = "dependency"
		}
		for path, want := range expected {
			reason, err := c.ExplainRetention(ctx, repo.ID, &client.ExplainRetentionParams{Path: path})
			mustV10(t, err)
			if reason.Reason != want || want == "unit" && reason.GuardPath != anchor {
				t.Fatalf("%s expected %s: %+v", path, want, reason)
			}
		}
		live, err := c.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: preview.PlanID})
		mustV10(t, err)
		history, err := c.ListRetentionHistory(ctx, repo.ID, nil)
		mustV10(t, err)
		var files, size int64
		mustV10(t, f.store.Pool().QueryRow(ctx, "SELECT asset_count,used_bytes FROM repositories WHERE id=$1", repo.ID).Scan(&files, &size))
		if inv := history.Items[0].Inventory; inv == nil || inv.AfterFiles != files || inv.AfterBytes != size {
			t.Fatal("inventory must include rewritten metadata", inv, files, size)
		}
		if !slices.Equal(live.DeletedPaths, preview.DeletedPaths) {
			t.Fatal(live)
		}
	}
	t.Run("snapshot", func(t *testing.T) {
		r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "guard-snapshot", Format: "maven", Type: "hosted"})
		mustV10(t, err)
		base := "/repository/" + r.Name + "/"
		var paths []string
		for i := 1; i <= 3; i++ {
			stem := fmt.Sprintf("org/demo/1-SNAPSHOT/demo-1-20261222.0%d0000-%d", i, i)
			paths = append(paths, stem)
			for _, ext := range []string{".jar", "-sources.jar"} {
				data := []byte(f.namespace + stem + ext)
				f.cleanupBlobs(t, data)
				request("PUT", base+stem+ext, "application/octet-stream", data, 201)
			}
		}
		run(r, paths[0]+".jar", paths[0]+"-sources.jar", paths[1]+".jar", paths[2]+".jar", "")
		request("GET", base+paths[0]+"-sources.jar", "", nil, 200)
		request("GET", base+paths[1]+".jar", "", nil, 404)
		request("GET", base+"org/demo/1-SNAPSHOT/maven-metadata.xml", "", nil, 200)
	})
	t.Run("manifest", func(t *testing.T) {
		r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "guard-images", Format: "oci", Type: "hosted"})
		mustV10(t, err)
		base := "/v2/" + r.Name + "/demo/"
		const mt = "application/vnd.oci.image.manifest.v1+json"
		var pinned string
		for i, tags := range [][]string{{"build", "stable"}, {"old"}, {"latest"}} {
			data := []byte(f.namespace + tags[0])
			f.cleanupBlobs(t, data)
			digest := sha256Hex(data)
			if i == 0 {
				pinned = digest
			}
			request("POST", base+"blobs/uploads/?digest=sha256:"+digest, "application/octet-stream", data, 201)
			manifest := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"%s","config":{"digest":"sha256:%s","size":%d,"mediaType":"application/octet-stream"},"layers":[]}`, mt, digest, len(data)))
			f.cleanupBlobs(t, manifest)
			for _, tag := range tags {
				request("PUT", base+"manifests/"+tag, mt, manifest, 201)
			}
		}
		const p = "manifests/tags/demo/"
		run(r, p+"build", p+"stable", p+"old", p+"latest", "blobs/"+pinned)
		request("GET", base+"manifests/stable", "", nil, 200)
		request("GET", base+"manifests/old", "", nil, 404)
		request("GET", base+"blobs/sha256:"+pinned, "", nil, 200)
	})
}
