package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/jobs"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	fsstore "github.com/ccsert/arka/internal/storage/fs"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

type promotionBlobProbe struct {
	*fsstore.Store
	reads, writes, corrupt *atomic.Int64
}

func (p promotionBlobProbe) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	p.reads.Add(1)
	if p.corrupt.Load() != 0 {
		return io.NopCloser(strings.NewReader("corrupt source bytes")), nil
	}
	return p.Store.Open(ctx, key)
}

func (p promotionBlobProbe) PutWithKey(ctx context.Context, body io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	p.writes.Add(1)
	return p.Store.PutWithKey(ctx, body, prepare)
}

func TestLiveBuildPropertiesAndPromotion(t *testing.T) {
	f := newOperationsFixture(t)
	f.kernel.Formats().MustRegister(npm.New())
	ctx := f.ctx
	bus := events.NewBus()
	guard := security.NewService(f.db, f.db, f.kernel.ResolveBlobStore, bus)
	blobs := spi.NewBlobStoreRegistry()
	var reads, writes, corrupt atomic.Int64
	blobs.MustRegister("fs", func(ctx context.Context, cfg json.RawMessage) (spi.BlobStore, error) {
		store, err := fsstore.Factory(ctx, cfg)
		if err != nil {
			return nil, err
		}
		return promotionBlobProbe{store.(*fsstore.Store), &reads, &writes, &corrupt}, nil
	})
	k := core.NewKernel(core.KernelOptions{Store: f.db, Auth: f.kernel.Auth(), Formats: f.kernel.Formats(), BlobStores: blobs,
		DownloadGuard: guard, DefaultPoolID: f.defaultPool.ID, Events: bus})
	t.Cleanup(func() { mustOperations(t, k.Shutdown(context.Background())) })
	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: k, Enterprise: f.db, Security: f.db, SecurityService: guard, Operations: f.db}).Handler())
	t.Cleanup(srv.Close)
	admin := client.New(srv.URL, f.auth.Token)
	member, err := admin.CreateUser(ctx, api.CreateUserRequest{Username: "build-member", Role: "member", Password: "build-e2e-password"})
	mustOperations(t, err)
	login, err := admin.Login(ctx, api.LoginRequest{Username: member.Username, Password: "build-e2e-password"})
	mustOperations(t, err)
	viewer := client.New(srv.URL, login.Token)

	poolConfig, err := json.Marshal(fsstore.Config{RootDir: t.TempDir()})
	mustOperations(t, err)
	crossPool, err := f.db.CreatePool(ctx, domain.StoragePool{Name: "build-cross-pool", Driver: "fs", Config: poolConfig})
	mustOperations(t, err)
	newRepo := func(name, pool string, quota int64) api.Repository {
		t.Helper()
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Format: "maven", Type: "hosted", PoolID: pool,
			WritePolicy: "allow_once", QuotaBytes: quota})
		mustOperations(t, err)
		return repo
	}
	source := newRepo("build-source", f.defaultPool.ID.String(), 0)
	target := newRepo("build-target", f.defaultPool.ID.String(), 0)
	cross := newRepo("build-cross", crossPool.ID.String(), 0)
	conflict := newRepo("build-conflict", f.defaultPool.ID.String(), 0)
	limited := newRepo("build-limited", f.defaultPool.ID.String(), 1)
	const path = "example/pkg/1.0/pkg-1.0.jar"
	const aux = "hidden/aux/1.0/aux-1.0.jar"
	const payload = "build promotion fixture bytes"

	upload := func(repo api.Repository, path, contents string) domain.Asset {
		t.Helper()
		mustOperations(t, admin.UploadAsset(ctx, repo.Name, path, strings.NewReader(contents), "application/octet-stream"))
		id, err := domain.ParseRepoID(repo.ID)
		mustOperations(t, err)
		a, err := f.db.GetAssetByPath(ctx, id, path)
		mustOperations(t, err)
		return a
	}
	a := upload(source, path, payload)
	hidden := upload(source, aux, "unrelated asset")
	old := upload(conflict, path, "different existing version")
	grant := func(repo api.Repository, permission, prefix string) {
		t.Helper()
		_, err := admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: member.ID, Permission: permission, PathPrefix: prefix})
		mustOperations(t, err)
	}
	grant(source, "read", "example/")

	t.Run("asset properties and scoped search", func(t *testing.T) {
		largeRunes := make([]rune, 1024)
		for i := range largeRunes {
			largeRunes[i] = 0x20000 + rune(i*29)
		}
		largeValue := string(largeRunes)
		props := []api.PropertyEntry{{Key: "qa.status", Value: "approved"}, {Key: "origin", Value: "a=b,c"}, {Key: "wide", Value: largeValue}}
		set, err := admin.SetAssetProperties(ctx, source.ID, a.ID.String(), api.SetAssetPropertiesRequest{Properties: props})
		mustOperations(t, err)
		if set.Total != 3 {
			t.Fatalf("set properties: %+v", set)
		}
		_, err = admin.SetAssetProperties(ctx, source.ID, hidden.ID.String(), api.SetAssetPropertiesRequest{Properties: props})
		mustOperations(t, err)
		got, err := viewer.GetAssetProperties(ctx, source.ID, a.ID.String())
		mustOperations(t, err)
		if got.Total != 3 {
			t.Fatalf("get properties: %+v", got)
		}
		_, err = viewer.GetAssetProperties(ctx, source.ID, hidden.ID.String())
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		_, err = admin.GetAssetProperties(ctx, target.ID, a.ID.String())
		assertBuildProblem(t, err, http.StatusNotFound, "not_found")
		_, err = viewer.SetAssetProperties(ctx, source.ID, a.ID.String(), api.SetAssetPropertiesRequest{Properties: props})
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		err = viewer.DeleteAssetProperty(ctx, source.ID, a.ID.String(), "origin")
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")

		search := &client.SearchAssetsParams{Repo: &source.Name, Property: []string{"qa.status=approved", "origin=a=b,c", "wide=" + largeValue}}
		page, err := viewer.SearchAssets(ctx, search)
		mustOperations(t, err)
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].AssetID != a.ID.String() {
			t.Fatalf("scoped property search: %+v", page)
		}
		search.Property = []string{"qa.status=approved", "origin=wrong"}
		page, err = admin.SearchAssets(ctx, search)
		mustOperations(t, err)
		if page.Total != 0 {
			t.Fatalf("property filters must use AND: %+v", page)
		}
		search.Property, search.CountMode, search.Limit = []string{"qa.status=approved"}, new("bounded"), new(1)
		first, err := admin.SearchAssets(ctx, search)
		mustOperations(t, err)
		if len(first.Items) != 1 || first.NextCursor == "" || first.TotalExact == nil || *first.TotalExact {
			t.Fatalf("first bounded page: %+v", first)
		}
		search.Cursor = &first.NextCursor
		second, err := admin.SearchAssets(ctx, search)
		mustOperations(t, err)
		if len(second.Items) != 1 || second.Items[0].AssetID == first.Items[0].AssetID {
			t.Fatalf("second bounded page: %+v", second)
		}
		search.Property = []string{"qa.status=rejected"}
		_, err = admin.SearchAssets(ctx, search)
		assertBuildProblem(t, err, http.StatusBadRequest, "invalid_input")

		grant(source, "write", "example/")
		mustOperations(t, viewer.DeleteAssetProperty(ctx, source.ID, a.ID.String(), "wide"))
		replaced, err := viewer.SetAssetProperties(ctx, source.ID, a.ID.String(), api.SetAssetPropertiesRequest{
			Mode: "replace", Properties: []api.PropertyEntry{{Key: "qa.status", Value: "approved"}},
		})
		mustOperations(t, err)
		if replaced.Total != 1 {
			t.Fatalf("replace properties: %+v", replaced)
		}
		overflow := make([]api.PropertyEntry, 64)
		for i := range overflow {
			overflow[i] = api.PropertyEntry{Key: fmt.Sprintf("extra-%d", i), Value: "v"}
		}
		_, err = viewer.SetAssetProperties(ctx, source.ID, a.ID.String(), api.SetAssetPropertiesRequest{Properties: overflow})
		assertBuildProblem(t, err, http.StatusBadRequest, "invalid_input")
		got, err = viewer.GetAssetProperties(ctx, source.ID, a.ID.String())
		mustOperations(t, err)
		if got.Total != 1 {
			t.Fatalf("overflow must roll back: %+v", got)
		}
	})

	req := api.CreateBuildRequest{Name: "ci-" + a.ID.String(), Number: "1", Status: "success", VCSRevision: "abc123",
		Artifacts:    []api.BuildArtifactReference{{RepositoryID: source.ID, Path: path, SHA256: a.SHA256, ModuleName: "main"}},
		Dependencies: []api.BuildDependency{{RepositoryID: &source.ID, Path: path}, {RepositoryID: new(""), Path: "third-party", SHA256: hidden.SHA256, Scope: "test"}},
		Properties:   []api.PropertyEntry{{Key: "branch", Value: "main"}, {Key: "pipeline", Value: "nightly"}}}
	var b api.BuildDetail

	t.Run("verify build lineage and fail-closed permissions", func(t *testing.T) {
		missing := req
		missing.Artifacts = []api.BuildArtifactReference{{RepositoryID: source.ID, Path: "example/missing.jar"}}
		_, err := viewer.CreateBuild(ctx, missing)
		assertBuildProblem(t, err, http.StatusNotFound, "not_found")
		denied := req
		denied.Artifacts = []api.BuildArtifactReference{{RepositoryID: source.ID, AssetID: hidden.ID.String()}}
		_, err = viewer.CreateBuild(ctx, denied)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")

		dependency := req
		dependency.Dependencies = []api.BuildDependency{{RepositoryID: &source.ID, Path: "example/missing.jar"}}
		_, err = viewer.CreateBuild(ctx, dependency)
		assertBuildProblem(t, err, http.StatusNotFound, "not_found")
		dependency.Dependencies[0] = api.BuildDependency{RepositoryID: &source.ID, Path: path, SHA256: hidden.SHA256}
		_, err = viewer.CreateBuild(ctx, dependency)
		assertBuildProblem(t, err, http.StatusBadRequest, "invalid_input")
		dependency.Name += "-private-dependency"
		dependency.Dependencies[0] = api.BuildDependency{RepositoryID: &conflict.ID, Path: path}
		privateDependency, err := admin.CreateBuild(ctx, dependency)
		mustOperations(t, err)
		defer func() { mustOperations(t, admin.DeleteBuild(ctx, privateDependency.ID)) }()
		_, err = viewer.GetBuild(ctx, privateDependency.ID)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		assertBuildProblem(t, viewer.DeleteBuild(ctx, privateDependency.ID), http.StatusForbidden, "forbidden")

		b, err = viewer.CreateBuild(ctx, req)
		mustOperations(t, err)
		_, err = admin.CreateBuild(ctx, req)
		assertBuildProblem(t, err, http.StatusConflict, "conflict")
		detail, err := viewer.GetBuild(ctx, b.ID)
		mustOperations(t, err)
		if !detail.CanDelete || len(detail.PromotionTargets) != 0 {
			t.Fatalf("write grant on source only: %+v", detail)
		}
		if detail.VCSRevision != "abc123" || len(detail.Artifacts) != 1 || len(detail.Dependencies) != 2 || detail.Dependencies[0].SHA256 != a.SHA256 ||
			detail.Artifacts[0].AssetID == nil || *detail.Artifacts[0].AssetID != a.ID.String() || detail.Artifacts[0].SizeBytes != int64(len(payload)) {
			t.Fatalf("lineage detail: %+v", detail)
		}
		denied.Name += "-denied"
		private, err := admin.CreateBuild(ctx, denied)
		mustOperations(t, err)
		t.Cleanup(func() { _ = admin.DeleteBuild(context.Background(), private.ID) })
		_, err = viewer.GetBuild(ctx, private.ID)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		err = viewer.DeleteBuild(ctx, private.ID)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		filter := &client.ListBuildsParams{Name: &req.Name, Property: []string{"branch=main", "pipeline=nightly"}, Limit: new(1)}
		page, err := viewer.ListBuilds(ctx, filter)
		mustOperations(t, err)
		if len(page.Items) != 1 || page.Total != 1 || page.Items[0].ID != b.ID {
			t.Fatalf("authorized filtered builds: %+v", page)
		}
		filter.Offset = new(1)
		page, err = viewer.ListBuilds(ctx, filter)
		mustOperations(t, err)
		if len(page.Items) != 0 || page.Total != 1 {
			t.Fatalf("authorized offset: %+v", page)
		}
	})
	if b.ID == "" {
		t.Fatal("build creation failed")
	}
	p := api.PromoteBuildRequest{SourceRepositoryID: source.ID, TargetRepositoryID: target.ID, DryRun: true, CopyProperties: true,
		Properties: []api.PropertyEntry{{Key: "promotion.status", Value: "prod"}, {Key: "qa.status", Value: "reviewed"}}}
	getAsset := func(repo api.Repository) (domain.Asset, error) {
		t.Helper()
		id, err := domain.ParseRepoID(repo.ID)
		mustOperations(t, err)
		return f.db.GetAssetByPath(ctx, id, path)
	}
	promote := func(req api.PromoteBuildRequest) api.PromoteBuildResponse {
		t.Helper()
		got, err := admin.PromoteBuild(ctx, b.ID, req)
		mustOperations(t, err)
		return got
	}

	t.Run("dry run, same-pool reference reuse and reindex", func(t *testing.T) {
		_, err := viewer.PromoteBuild(ctx, b.ID, p)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		grant(limited, "write", "other-path/")
		grant(target, "write", "example/")
		permitted, err := viewer.GetBuild(ctx, b.ID)
		mustOperations(t, err)
		if len(permitted.PromotionTargets) != 1 || permitted.PromotionTargets[0].SourceRepositoryID != source.ID || !slices.Equal(permitted.PromotionTargets[0].TargetRepositoryIDs, []string{target.ID}) {
			t.Fatalf("promotion choices must check the actual paths: %+v", permitted.PromotionTargets)
		}
		reads.Store(0)
		writes.Store(0)
		plan, err := viewer.PromoteBuild(ctx, b.ID, p)
		mustOperations(t, err)
		if plan.Status != "planned" || !slices.Equal(plan.PromotedPaths, []string{path}) || plan.Promotion != nil {
			t.Fatalf("dry run result: %+v", plan)
		}
		_, err = getAsset(target)
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("dry run created target: %v", err)
		}
		detail, err := admin.GetBuild(ctx, b.ID)
		mustOperations(t, err)
		if len(detail.Promotions) != 0 {
			t.Fatalf("dry run recorded history: %+v", detail.Promotions)
		}
		p.DryRun = false
		out, err := viewer.PromoteBuild(ctx, b.ID, p)
		mustOperations(t, err)
		copied, err := getAsset(target)
		mustOperations(t, err)
		if out.Status != "completed" || out.Promotion == nil || copied.BlobID != a.BlobID || reads.Load() != 0 || writes.Load() != 0 {
			t.Fatalf("same-pool promotion: %+v, blob=%s, reads=%d, writes=%d", out, copied.BlobID, reads.Load(), writes.Load())
		}
		props, err := admin.GetAssetProperties(ctx, target.ID, copied.ID.String())
		mustOperations(t, err)
		if props.Total != 2 || props.Items[0].Value != "prod" || props.Items[1].Value != "reviewed" {
			t.Fatalf("copied properties: %+v", props)
		}
		retry := promote(p)
		if retry.Promotion == nil || retry.Promotion.PromotedCount != 0 || !slices.Equal(retry.SkippedPaths, []string{path}) {
			t.Fatalf("identical target must be skipped: %+v", retry)
		}
		jobs, err := admin.ListJobs(ctx, &client.ListJobsParams{Kind: new("metadata_reindex"), RepoID: &target.ID})
		mustOperations(t, err)
		if jobs.Total != 1 {
			t.Fatalf("reindex jobs: %+v", jobs)
		}
	})

	t.Run("cross-pool registration rolls back with catalog", func(t *testing.T) {
		_, err := f.db.Pool().Exec(ctx, `
			CREATE FUNCTION reject_fixture_promotion() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF NEW.comment = 'rollback fixture' THEN
					RAISE EXCEPTION 'promotion commit rejected by fixture';
				END IF;
				RETURN NEW;
			END;
			$$;
			CREATE TRIGGER reject_fixture_promotion BEFORE INSERT ON build_promotions
			FOR EACH ROW EXECUTE FUNCTION reject_fixture_promotion();
		`)
		mustOperations(t, err)
		defer func() {
			_, err := f.db.Pool().Exec(ctx, "DROP TRIGGER reject_fixture_promotion ON build_promotions; DROP FUNCTION reject_fixture_promotion()")
			mustOperations(t, err)
		}()
		failing := p
		failing.TargetRepositoryID, failing.Comment = cross.ID, "rollback fixture"
		_, err = admin.PromoteBuild(ctx, b.ID, failing)
		assertBuildProblem(t, err, http.StatusInternalServerError, "internal_error")
		var count, released int
		mustOperations(t, f.db.Pool().QueryRow(ctx, "SELECT count(*) FROM blobs WHERE pool_id=$1", crossPool.ID).Scan(&count))
		mustOperations(t, f.db.Pool().QueryRow(ctx, `SELECT count(*) FROM pending_blob_deletes
			WHERE pool_id=$1 AND sha256=$2 AND NOT write_unconfirmed AND lease_expires_at IS NULL`, crossPool.ID, a.SHA256).Scan(&released))
		if count != 0 || released != 1 {
			t.Fatalf("target blob rows=%d, released write intents=%d", count, released)
		}
		_, err = getAsset(cross)
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("rollback left a target asset: %v", err)
		}
	})

	t.Run("cross-pool copy verifies source bytes", func(t *testing.T) {
		p.TargetRepositoryID = cross.ID
		corrupt.Store(1)
		_, err := admin.PromoteBuild(ctx, b.ID, p)
		corrupt.Store(0)
		assertBuildProblem(t, err, http.StatusBadRequest, "checksum_mismatch")
		_, err = getAsset(cross)
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("checksum mismatch left a target: %v", err)
		}
		reads.Store(0)
		writes.Store(0)
		out := promote(p)
		copied, err := getAsset(cross)
		mustOperations(t, err)
		if out.Status != "completed" || copied.BlobID == a.BlobID || copied.SHA256 != a.SHA256 || reads.Load() != 1 || writes.Load() != 1 {
			t.Fatalf("cross-pool promotion: %+v, blob=%s, reads=%d, writes=%d", out, copied.BlobID, reads.Load(), writes.Load())
		}
		raw, _ := licenseDownload(t, admin, cross.Name, path, http.StatusOK)
		if raw != payload {
			t.Fatalf("cross-pool download = %q", raw)
		}
		_, err = viewer.GetBuild(ctx, b.ID)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		assertBuildProblem(t, viewer.DeleteBuild(ctx, b.ID), http.StatusForbidden, "forbidden")
		grant(cross, "read", "example/")
		readOnlyHistory, err := viewer.GetBuild(ctx, b.ID)
		mustOperations(t, err)
		if readOnlyHistory.CanDelete {
			t.Fatal("read-only promotion target must prevent build deletion")
		}
		assertBuildProblem(t, viewer.DeleteBuild(ctx, b.ID), http.StatusForbidden, "forbidden")

	})

	t.Run("mixed batch leaves all target assets unchanged", func(t *testing.T) {
		mixed := newRepo("build-mixed", f.defaultPool.ID.String(), 0)
		existing := upload(mixed, aux, "different auxiliary content")
		batch := req
		batch.Number = "atomic"
		batch.Artifacts = append(slices.Clone(req.Artifacts), api.BuildArtifactReference{RepositoryID: source.ID, Path: aux})
		mixedBuild, err := admin.CreateBuild(ctx, batch)
		mustOperations(t, err)
		defer func() { mustOperations(t, admin.DeleteBuild(ctx, mixedBuild.ID)) }()
		mixedRequest := api.PromoteBuildRequest{SourceRepositoryID: source.ID, TargetRepositoryID: mixed.ID, DryRun: true}
		plan, err := admin.PromoteBuild(ctx, mixedBuild.ID, mixedRequest)
		mustOperations(t, err)
		if plan.Status != "blocked" || !slices.Equal(plan.PromotedPaths, []string{path}) ||
			len(plan.BlockedItems) != 1 || plan.BlockedItems[0].Path != aux {
			t.Fatalf("mixed dry run: %+v", plan)
		}
		mixedRequest.DryRun = false
		out, err := admin.PromoteBuild(ctx, mixedBuild.ID, mixedRequest)
		mustOperations(t, err)
		if out.Status != "blocked" || len(out.PromotedPaths) != 0 || out.Promotion != nil {
			t.Fatalf("mixed promotion committed a partial batch: %+v", out)
		}
		_, err = getAsset(mixed)
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Fatalf("eligible asset was committed in a blocked batch: %v", err)
		}
		current, err := f.db.GetAssetByPath(ctx, existing.RepoID, aux)
		mustOperations(t, err)
		if current.BlobID != existing.BlobID {
			t.Fatalf("blocked path changed: %+v", current)
		}
	})

	t.Run("conflict, quota, quarantine and license policy", func(t *testing.T) {
		assertBlock := func(repo api.Repository, dryRun bool, code, messagePart string) {
			t.Helper()
			p.TargetRepositoryID, p.DryRun = repo.ID, dryRun
			out := promote(p)
			if out.Status != "blocked" || out.Promotion != nil || len(out.PromotedPaths) != 0 || len(out.BlockedItems) != 1 ||
				out.BlockedItems[0].Path != path || out.BlockedItems[0].Code != code || !strings.Contains(out.BlockedItems[0].Message, messagePart) {
				t.Fatalf("blocked promotion: %+v", out)
			}
		}
		assertBlock(conflict, false, "conflict", "immutable")
		still, err := getAsset(conflict)
		mustOperations(t, err)
		if still.BlobID != old.BlobID || still.SHA256 != old.SHA256 {
			t.Fatalf("conflict overwrote target: %+v", still)
		}
		assertBlock(limited, true, "quota_exceeded", "quota")
		p.DryRun = false
		_, err = admin.PromoteBuild(ctx, b.ID, p)
		assertBuildProblem(t, err, http.StatusInsufficientStorage, "quota_exceeded")
		policy := api.UpsertSecurityPolicyRequest{ScannerDriver: "grype", QuarantineEnabled: true, BlockUnscanned: true, BlockSeverity: "high"}
		_, err = admin.UpsertRepositorySecurityPolicy(ctx, source.ID, policy)
		mustOperations(t, err)
		assertBlock(limited, false, "quarantined", "scanning")
		policy.QuarantineEnabled = false
		_, err = admin.UpsertRepositorySecurityPolicy(ctx, source.ID, policy)
		mustOperations(t, err)
		// Run queued reindexes before the scanner fixture claims its own job.
		reindexes, err := admin.ListJobs(ctx, &client.ListJobsParams{Kind: new("metadata_reindex")})
		mustOperations(t, err)
		if reindexes.Total != 2 {
			t.Fatalf("expected two reindexes: %+v", reindexes)
		}
		worker := jobs.NewWorker(jobs.Options{Store: f.db, Repositories: k, PollInterval: 10 * time.Millisecond})
		worker.Start()
		defer func() { mustOperations(t, worker.Shutdown(ctx)) }()
		for _, job := range reindexes.Items {
			f.awaitJob(t, job.ID, func(j api.AsyncJob) bool { return j.Status == "succeeded" })
		}
		mustOperations(t, worker.Shutdown(ctx))
		seedLicenseEvidence(t, ctx, f.db, a.RepoID, path, cdxLicenseFixture, emptySPDX)
		_, err = admin.UpdateRepositoryLicensePolicy(ctx, source.ID, api.LicensePolicyInput{
			LicensePolicyMode: "enforce", DeniedLicenses: &[]string{"GPL-3.0-only"},
		})
		mustOperations(t, err)
		assertBlock(limited, true, "quarantined", "license")
		assertBlock(limited, false, "quarantined", "license")
		p.EnforcePolicyGate = new(false)
		_, err = viewer.PromoteBuild(ctx, b.ID, p)
		assertBuildProblem(t, err, http.StatusForbidden, "forbidden")
		assertBlock(limited, true, "quota_exceeded", "quota")
	})

	t.Run("history, audit and delete leaves assets", func(t *testing.T) {
		detail, err := admin.GetBuild(ctx, b.ID)
		mustOperations(t, err)
		if len(detail.Promotions) != 3 {
			t.Fatalf("promotion history: %+v", detail.Promotions)
		}
		audits, err := admin.ListAuditEvents(ctx, &client.ListAuditEventsParams{Action: new("build.promoted"), Q: &b.ID})
		mustOperations(t, err)
		if audits.Total != 3 || audits.Items[0].RequestID == "" {
			t.Fatalf("promotion audits: %+v", audits)
		}
		props, err := admin.ListAuditEvents(ctx, &client.ListAuditEventsParams{Action: new("asset.properties.updated"), Q: new(a.ID.String())})
		mustOperations(t, err)
		if props.Total != 3 {
			t.Fatalf("property audits: %+v", props)
		}
		grant(cross, "write", "example/")
		mustOperations(t, viewer.DeleteBuild(ctx, b.ID))
		_, err = admin.GetBuild(ctx, b.ID)
		assertBuildProblem(t, err, http.StatusNotFound, "not_found")
		_, err = getAsset(source)
		mustOperations(t, err)
		_, err = getAsset(target)
		mustOperations(t, err)
	})
	t.Run("npm packuments preserve existing versions and tags", func(t *testing.T) {
		testNPMBuildPromotion(t, f, k, admin)
	})

}

func assertBuildProblem(t *testing.T, err error, status int, code string) {
	t.Helper()
	if !operationProblem(err, status, code) {
		t.Fatalf("expected problem %d %s, got %v", status, code, err)
	}
}
