package e2e

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func recoveryFixture(t *testing.T) (v10Fixture, *retention.Service, func() string, func(string, domain.Role) *client.Client) {
	t.Helper()
	f := newV10Fixture(t, "arka-recovery", raw.New(), maven.New(), npm.New(), oci.New())
	ctx := f.ctx
	service := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, nil)
	service.SetSemanticRuntime(f.kernel)
	service.SetLocker(f.store)
	start := func() string {
		server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Retention: service, Enterprise: f.store, Operations: f.store}).Handler())
		t.Cleanup(server.Close)
		return server.URL
	}
	url := start()
	login := func(name string, role domain.Role) *client.Client {
		u, err := f.store.CreateUser(ctx, domain.User{ID: domain.NewUserID(), Username: name, Role: role})
		mustV10(t, err)
		token, _, err := f.auth.IssueSessionToken(u)
		mustV10(t, err)
		return client.New(url, token)
	}
	return f, service, start, login
}

func TestLiveRetentionRecovery(t *testing.T) {
	f, service, start, login := recoveryFixture(t)
	ctx := f.ctx
	admin, other, reader := login("operator", domain.RoleAdmin), login("other", domain.RoleAdmin), login("reader", domain.RoleMember)
	repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "restore-test", Type: "hosted", Format: "raw"})
	mustV10(t, err)
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	put := func(path, data string) {
		content := []byte(f.namespace + data)
		f.cleanupBlobs(t, content)
		mustV10(t, admin.UploadAsset(ctx, repo.Name, path, bytes.NewReader(content), "application/octet-stream"))
	}
	put("ci/one", "same")
	put("ci/two", "same")
	a, err := f.store.GetAssetByPath(ctx, id, "ci/one")
	mustV10(t, err)
	_, err = admin.SetAssetProperties(ctx, repo.ID, a.ID.String(), api.SetAssetPropertiesRequest{Properties: []api.PropertyEntry{{Key: "channel", Value: "test"}}})
	mustV10(t, err)
	scanID := domain.NewVulnerabilityScanID()
	_, err = f.store.Pool().Exec(ctx, `INSERT INTO vulnerability_scans(id,repo_id,asset_id,asset_path,sha256,scanner,status,critical_count) VALUES ($1,$2,$3,$4,$5,'builtin','completed',1)`, scanID, id, a.ID, a.Path, a.SHA256)
	mustV10(t, err)
	rule := api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, PathPrefix: "ci/", MinSizeBytes: 1}
	saved, err := admin.UpsertRepositoryRetention(ctx, repo.ID, rule)
	mustV10(t, err)
	if !saved.RecoverySupported || saved.RecoveryDays != 0 {
		t.Fatal(saved)
	}
	protect := api.SetRecoveryDaysRequest{ExpectedUpdatedAt: saved.UpdatedAt, Days: 7}
	_, err = reader.SetRecoveryDays(ctx, repo.ID, protect)
	expectArkaStatus(t, err, 403)
	settings, err := admin.SetRecoveryDays(ctx, repo.ID, protect)
	mustV10(t, err)
	if settings.RecoveryDays != 7 {
		t.Fatal(settings)
	}
	_, err = admin.SetRecoveryDays(ctx, repo.ID, protect)
	expectArkaStatus(t, err, 409)
	unsupported, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "unsupported", Type: "proxy", Format: "oci", Upstream: &api.UpstreamConfigInput{URL: "https://registry.example.test"}})
	mustV10(t, err)
	_, err = admin.SetRecoveryDays(ctx, unsupported.ID, protect)
	expectArkaStatus(t, err, 400)
	clean := func() string {
		preview, err := admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if preview.DeletedAssets != 2 {
			t.Fatal(preview)
		}
		_, err = admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: preview.PlanID})
		mustV10(t, err)
		return preview.PlanID
	}
	plan := clean()
	if _, err = f.store.GetAssetByPath(ctx, id, "ci/one"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatal(err)
	}
	history, err := admin.ListRetentionHistory(ctx, repo.ID, nil)
	mustV10(t, err)
	if history.Total != 1 || history.Items[0].RecoverUntil == nil || history.Items[0].RestoredAt != nil {
		t.Fatal(history)
	}
	expectArkaStatus(t, admin.DeleteRepository(ctx, repo.ID), 409)
	storeRepo, err := f.store.GetRepository(ctx, id)
	mustV10(t, err)
	_, err = reader.GetStoragePoolUsage(ctx, storeRepo.PoolID.String())
	expectArkaStatus(t, err, 403)
	usage := func() api.StoragePoolUsage {
		t.Helper()
		v, err := admin.GetStoragePoolUsage(ctx, storeRepo.PoolID.String())
		mustV10(t, err)
		if v.ActiveBytes+v.HeldBytes+v.ReclaimableBytes != v.PhysicalBytes || v.ActiveBlobs+v.HeldBlobs+v.ReclaimableBlobCount != v.BlobCount || len(v.History) == 0 {
			t.Fatal(v)
		}
		return v
	}
	totals := func(v api.StoragePoolUsage) api.PoolUsageDay {
		var total api.PoolUsageDay
		for _, d := range v.History {
			total.RemovedBytes += d.RemovedBytes
			total.RestoredBytes += d.RestoredBytes
			total.CollectedBytes += d.CollectedBytes
		}
		return total
	}
	held := usage()
	if held.HeldBytes != a.SizeBytes || held.HeldBlobs != 1 || held.ReclaimableBytes != 0 || held.LogicalBytes != 0 || totals(held).RemovedBytes != a.SizeBytes*2 || totals(held).CollectedBytes != 0 {
		t.Fatal(held)
	}
	pool, err := f.store.GetPool(ctx, storeRepo.PoolID)
	mustV10(t, err)
	pool.Config = []byte(`{"bucket":"another"}`)
	if _, err := f.store.UpdatePool(ctx, pool); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("pool moved: %v", err)
	}
	// A stale GC candidate also has to survive the second check under the blob lock.
	collected, err := f.store.CollectBlob(ctx, domain.Blob{ID: a.BlobID, PoolID: storeRepo.PoolID, SHA256: a.SHA256}, func(context.Context, string) error {
		t.Fatal("attempted to remove a protected object")
		return nil
	})
	mustV10(t, err)
	if collected {
		t.Fatal("stale GC claim accepted")
	}
	gc := func(dry bool) domain.BlobGCResult {
		res, err := service.RunBlobGC(ctx, domain.Principal{Authenticated: true, Role: domain.RoleAdmin}, dry, 100)
		mustV10(t, err)
		return res
	}
	for _, dry := range []bool{true, false, false} {
		if res := gc(dry); res.OrphanedBlobs != 0 {
			t.Fatal(res)
		}
	}
	preview := func() api.RestoreSummary {
		out, err := admin.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "preview"})
		mustV10(t, err)
		return out
	}
	confirm := func(who *client.Client, token string) (api.RestoreSummary, error) {
		return who.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "restore", Token: token})
	}
	initial := preview()
	if initial.Token == "" || initial.Files != 2 || initial.Bytes != a.SizeBytes*2 {
		t.Fatal(initial)
	}
	_, err = confirm(reader, initial.Token)
	expectArkaStatus(t, err, 403)
	_, err = confirm(other, initial.Token)
	expectArkaStatus(t, err, 409)
	put("ci/one", "replacement")
	_, err = confirm(admin, initial.Token)
	expectArkaStatus(t, err, 409)
	if conflict := preview(); conflict.Token != "" || conflict.Conflicts != 1 || conflict.FirstConflict != "ci/one" {
		t.Fatal(conflict)
	}
	if _, err = f.store.GetAssetByPath(ctx, id, "ci/two"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatal("partial restore", err)
	}
	replacement, err := f.store.GetAssetByPath(ctx, id, "ci/one")
	mustV10(t, err)
	if replacement.SHA256 == a.SHA256 {
		t.Fatal("overwrote a new path")
	}
	mustV10(t, admin.DeleteRepositoryAsset(ctx, repo.ID, &client.DeleteRepositoryAssetParams{Path: "ci/one"}))
	_, err = admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{QuotaBytes: new(int64(1))})
	mustV10(t, err)
	if blocked := preview(); blocked.Token != "" || blocked.QuotaBytes != 1 {
		t.Fatal(blocked)
	}
	_, err = admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{QuotaBytes: new(int64(0))})
	mustV10(t, err)
	rule.ManualOnly = false
	rule.ExpectedUpdatedAt = &settings.UpdatedAt
	active, err := admin.UpsertRepositoryRetention(ctx, repo.ID, rule)
	mustV10(t, err)
	if active.RecoveryDays != 7 {
		t.Fatal(active)
	}
	_, err = admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: active.UpdatedAt, Days: 0})
	expectArkaStatus(t, err, 409)
	token := preview().Token
	peer := client.New(start(), admin.Token)
	result, err := confirm(peer, token)
	mustV10(t, err)
	if result.RestoredAt == nil || result.Files != 2 {
		t.Fatal(result)
	}
	again, err := confirm(admin, token)
	mustV10(t, err)
	if again.RestoredAt == nil || !again.RestoredAt.Equal(*result.RestoredAt) {
		t.Fatal(again)
	}
	v := usage()
	overview, err := admin.GetRetentionOverview(ctx, nil)
	mustV10(t, err)
	if overview.Totals.RestoredBytes != 2*a.SizeBytes || overview.Totals.RestoredFiles != 2 {
		t.Fatal(overview)
	}
	if v.ActiveBytes != a.SizeBytes || v.HeldBytes != 0 || v.LogicalBytes != 2*a.SizeBytes || totals(v).RestoredBytes != 2*a.SizeBytes {
		t.Fatal(v)
	}
	policy, err := admin.GetRepositoryRetention(ctx, repo.ID)
	mustV10(t, err)
	if !policy.ManualOnly || policy.RecoveryDays != 7 {
		t.Fatal(policy)
	}
	restored, err := f.store.GetAssetByPath(ctx, id, "ci/one")
	mustV10(t, err)
	if restored.BlobID != a.BlobID || !a.CreatedAt.Equal(restored.CreatedAt) || !a.UpdatedAt.Equal(restored.UpdatedAt) || a.Uploader != restored.Uploader {
		t.Fatal(restored)
	}
	var critical int
	mustV10(t, f.store.Pool().QueryRow(ctx, "SELECT critical_count FROM vulnerability_scans WHERE asset_id=$1 AND id=$2", restored.ID, scanID).Scan(&critical))
	if critical != 1 {
		t.Fatal("completed vulnerability evidence lost")
	}
	props, err := admin.GetAssetProperties(ctx, repo.ID, restored.ID.String())
	mustV10(t, err)
	if props.Total != 1 || props.Items[0].Value != "test" {
		t.Fatal(props)
	}
	var data bytes.Buffer
	mustV10(t, admin.DownloadAsset(ctx, repo.Name, "ci/two", &data))
	if data.String() != f.namespace+"same" {
		t.Fatal("wrong bytes")
	}
	gc(false)
	before := totals(usage())
	plan = clean()
	_, err = admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: policy.UpdatedAt, Days: 0})
	mustV10(t, err)
	token = preview().Token
	if token == "" {
		t.Fatal("disabling protection shortened a previous hold")
	}
	_, err = f.store.Pool().Exec(ctx, "UPDATE retention_run_plans SET recover_until=$2 WHERE id=$1", plan, time.Now().Add(-time.Hour))
	mustV10(t, err)
	_, err = confirm(admin, token)
	expectArkaStatus(t, err, 409)
	// The other repository still needs the bytes when the last recovery hold expires.
	shared, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "recovery-peer", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	mustV10(t, admin.UploadAsset(ctx, shared.Name, "kept", bytes.NewReader([]byte(f.namespace+"same")), ""))
	if res := gc(false); res.DeletedBlobs != 0 {
		t.Fatal(res)
	}
	data.Reset()
	mustV10(t, admin.DownloadAsset(ctx, shared.Name, "kept", &data))
	if v := usage(); v.HeldBytes != 0 || v.ActiveBytes != a.SizeBytes || totals(v).CollectedBytes != before.CollectedBytes {
		t.Fatal(v)
	}
	if data.String() != f.namespace+"same" {
		t.Fatal("shared bytes changed")
	}
	mustV10(t, admin.DeleteRepositoryAsset(ctx, shared.ID, &client.DeleteRepositoryAssetParams{Path: "kept"}))
	if res := gc(false); res.DeletedBlobs != 1 {
		t.Fatal(res)
	}
	if res := gc(false); res.DeletedBlobs != 0 {
		t.Fatal(res)
	}

	after := totals(usage())
	if after.CollectedBytes-before.CollectedBytes != a.SizeBytes || after.RemovedBytes-before.RemovedBytes != 2*a.SizeBytes {
		t.Fatal(before, after)
	}
}

func TestLiveManualRecovery(t *testing.T) {
	f, _, _, login := recoveryFixture(t)
	ctx := f.ctx
	admin, reader := login("operator", domain.RoleAdmin), login("reader", domain.RoleMember)
	repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "manual-bin", Type: "hosted", Format: "raw", WritePolicy: "allow"})
	mustV10(t, err)
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	put := func(path, data string) {
		content := []byte(f.namespace + data)
		f.cleanupBlobs(t, content)
		mustV10(t, admin.UploadAsset(ctx, repo.Name, path, bytes.NewReader(content), "application/octet-stream"))
	}
	path := "pkg/one"
	put(path, "one")
	put("pkg/two", "two")
	put("pkg-sibling/x", "other")
	saved, err := admin.UpsertRepositoryRetention(ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, PathPrefix: "ci/", MinSizeBytes: 1})
	mustV10(t, err)
	settings, err := admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: saved.UpdatedAt, Days: 3})
	mustV10(t, err)
	impact, err := admin.GetAssetDeleteImpact(ctx, repo.ID, &client.GetAssetDeleteImpactParams{Path: &path})
	mustV10(t, err)
	if impact.RecoveryDays != 3 {
		t.Fatal(impact)
	}
	file := &client.DeleteRepositoryAssetParams{Path: path, RecoveryDays: &impact.RecoveryDays}
	expectArkaStatus(t, admin.DeleteRepositoryAsset(ctx, repo.ID, file), 400)
	file.ExpectedSha256 = &impact.SHA256
	expectArkaStatus(t, reader.DeleteRepositoryAsset(ctx, repo.ID, file), 403)
	settings, err = admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: settings.UpdatedAt, Days: 5})
	mustV10(t, err)
	expectArkaStatus(t, admin.DeleteRepositoryAsset(ctx, repo.ID, file), 409)
	_, err = f.store.GetAssetByPath(ctx, id, path)
	mustV10(t, err)
	// Holds and protected prefixes apply to retention runs, never an
	// explicitly reviewed manual deletion or its receipt.
	_, err = admin.SetRetentionProtection(ctx, repo.ID, api.SetRetentionProtectionRequest{ExpectedUpdatedAt: settings.UpdatedAt, BuildProtection: "off", ProtectedPrefix: "pkg/"})
	mustV10(t, err)
	mustV10(t, admin.ChangeRetentionHolds(ctx, repo.ID, api.ChangeRetentionHoldsRequest{Action: "protect", Targets: []api.RetentionHoldTarget{{Path: path, SHA256: impact.SHA256}}}))
	days := 5
	file.RecoveryDays = &days
	mustV10(t, admin.DeleteRepositoryAsset(ctx, repo.ID, file))
	receipt := func(target string, count int64) string {
		h, err := admin.ListRetentionHistory(ctx, repo.ID, nil)
		mustV10(t, err)
		if h.Total != count || h.Items[0].ManualTarget != target || h.Items[0].RecoverUntil == nil || h.Items[0].Scheduled || h.Items[0].LogicalBytes == 0 {
			t.Fatal(h)
		}
		plan := h.Items[0].PlanID
		items, err := admin.ListRetentionHistoryItems(ctx, repo.ID, plan, nil)
		mustV10(t, err)
		if items.Total != count || items.Items[0].Path != path {
			t.Fatal(items)
		}
		_, err = admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: plan})
		expectArkaStatus(t, err, 409)
		return plan
	}
	restore := func(plan string, count int64) {
		preview := api.RestoreRetentionRequest{Action: "preview"}
		_, err := reader.RestoreRetention(ctx, repo.ID, plan, preview)
		expectArkaStatus(t, err, 403)
		r, err := admin.RestoreRetention(ctx, repo.ID, plan, preview)
		mustV10(t, err)
		if r.Files != count || r.Token == "" {
			t.Fatal(r)
		}
		result, err := admin.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "restore", Token: r.Token})
		mustV10(t, err)
		if result.RestoredAt == nil {
			t.Fatal(result)
		}
		a, err := f.store.GetAssetByPath(ctx, id, path)
		mustV10(t, err)
		if a.SHA256 != impact.SHA256 {
			t.Fatal(a)
		}
	}
	restore(receipt(path, 1), 1)
	bin := func(want int64) {
		h, err := admin.ListRetentionHistory(ctx, repo.ID, &client.ListRetentionHistoryParams{RecoverableOnly: new(true)})
		mustV10(t, err)
		if h.Total != want {
			t.Fatal(h)
		}
	}
	bin(0)
	preview := func() api.DeleteDirectoryRequest {
		d, err := admin.PreviewDirectoryDelete(ctx, repo.ID, api.PreviewDirectoryDeleteRequest{Prefix: "pkg/"})
		mustV10(t, err)
		if d.RecoveryDays != 5 || d.Fingerprint == "" || d.MatchedCount != 2 {
			t.Fatal(d)
		}
		return api.DeleteDirectoryRequest{Prefix: d.Prefix, ConfirmPrefix: d.Prefix, ExpectedFingerprint: d.Fingerprint, RecoveryDays: d.RecoveryDays}
	}
	directory := preview()
	put("pkg/two", "new")
	_, err = admin.DeleteRepositoryDirectory(ctx, repo.ID, directory)
	expectArkaStatus(t, err, 409)
	directory.ExpectedFingerprint = ""
	_, err = admin.DeleteRepositoryDirectory(ctx, repo.ID, directory)
	expectArkaStatus(t, err, 400)
	_, err = admin.DeleteRepositoryDirectory(ctx, repo.ID, preview())
	mustV10(t, err)
	plan := receipt("pkg/", 2)
	bin(1)
	_, err = f.store.GetAssetByPath(ctx, id, "pkg-sibling/x")
	mustV10(t, err)
	put("pkg/two", "occupied")
	collision, err := admin.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "preview"})
	mustV10(t, err)
	if collision.Conflicts != 1 || collision.Token != "" {
		t.Fatal(collision)
	}
	mustV10(t, admin.DeleteRepositoryAsset(ctx, repo.ID, &client.DeleteRepositoryAssetParams{Path: "pkg/two"}))
	restore(plan, 2)
	bin(0)
	a, err := f.store.GetAssetByPath(ctx, id, "pkg/two")
	mustV10(t, err)
	if a.SHA256 != sha256Hex([]byte(f.namespace+"new")) {
		t.Fatal(a)
	}
	summary, err := admin.GetRetentionOverview(ctx, nil)
	mustV10(t, err)
	if summary.Total != 0 {
		t.Fatal(summary)
	}
}
