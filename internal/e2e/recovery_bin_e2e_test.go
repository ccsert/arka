package e2e

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveRecoveryBin(t *testing.T) {
	f, _, _, login := recoveryFixture(t)
	ctx := f.ctx
	admin, reader := login("operator", domain.RoleAdmin), login("reader", domain.RoleMember)
	_, err := reader.ListRecoveryBatches(ctx, nil)
	expectArkaStatus(t, err, 403)
	list := func(q *client.ListRecoveryBatchesParams) api.RecoveryPage {
		t.Helper()
		p, err := admin.ListRecoveryBatches(ctx, q)
		mustV10(t, err)
		return p
	}
	if p := list(nil); p.Total != 0 || p.Items == nil || p.HeldBytes != 0 {
		t.Fatal(p)
	}
	setup := func(name string, days int) api.Repository {
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: "raw", WritePolicy: "allow"})
		mustV10(t, err)
		policy, err := admin.UpsertRepositoryRetention(ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, PathPrefix: "ci/", MinSizeBytes: 1})
		mustV10(t, err)
		_, err = admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: policy.UpdatedAt, Days: days})
		mustV10(t, err)
		return repo
	}
	a, b := setup("bin-a", 7), setup("bin-b", 1)
	put := func(r api.Repository, path, data string) int64 {
		content := []byte(f.namespace + data)
		f.cleanupBlobs(t, content)
		mustV10(t, admin.UploadAsset(ctx, r.Name, path, bytes.NewReader(content), "application/octet-stream"))
		return int64(len(content))
	}
	shared := put(a, "ci/a", "shared")
	held := put(a, "ci/z_final.txt", "held")
	put(a, "ci/b", "held")
	put(b, "docs/x", "held")
	put(b, "live", "shared")
	run, err := admin.RunRepositoryRetention(ctx, a.ID, api.RetentionRunRequest{DryRun: true})
	mustV10(t, err)
	_, err = admin.RunRepositoryRetention(ctx, a.ID, api.RetentionRunRequest{PlanID: run.PlanID})
	mustV10(t, err)
	dir, err := admin.PreviewDirectoryDelete(ctx, b.ID, api.PreviewDirectoryDeleteRequest{Prefix: "docs/"})
	mustV10(t, err)
	_, err = admin.DeleteRepositoryDirectory(ctx, b.ID, api.DeleteDirectoryRequest{Prefix: dir.Prefix, ConfirmPrefix: dir.Prefix, ExpectedFingerprint: dir.Fingerprint, RecoveryDays: dir.RecoveryDays})
	mustV10(t, err)
	one, day, far := 1, 24, 100
	p := list(&client.ListRecoveryBatchesParams{Limit: &one})
	if p.Total != 2 || p.Expiring != 1 || p.Files != 4 || p.LogicalBytes != shared+3*held ||
		p.HeldBytes != held || p.SharedBytes != shared ||
		len(p.Items) != 1 || p.Items[0].Source != "directory" || p.Items[0].Target != "docs/" {
		t.Fatal(p)
	}
	plan := p.Items[0].PlanID
	if p = list(&client.ListRecoveryBatchesParams{Offset: &far}); p.Total != 2 || len(p.Items) != 0 || p.HeldBytes != held {
		t.Fatal(p)
	}
	if p = list(&client.ListRecoveryBatchesParams{ExpiresWithinHours: &day}); p.Total != 1 || p.Items[0].PlanID != plan || p.SharedBytes != 0 {
		t.Fatal(p)
	}
	for _, q := range []string{"BIN-A", run.PlanID, "Z_FINAL", "_"} {
		p = list(&client.ListRecoveryBatchesParams{Q: &q})
		if p.Total != 1 || p.Items[0].PlanID != run.PlanID || p.Files != 3 || p.Items[0].Source != "manual" ||
			p.LogicalBytes != 2*held+shared || q == "Z_FINAL" && p.Items[0].MatchedPath != "ci/z_final.txt" {
			t.Fatal(q, p)
		}
	}
	src := "directory"
	if p = list(&client.ListRecoveryBatchesParams{Source: &src, RepoID: &a.ID}); p.Total != 0 || p.Files != 0 || p.HeldBytes != 0 {
		t.Fatal(p)
	}
	if p = list(&client.ListRecoveryBatchesParams{Source: &src, RepoID: &b.ID}); p.Total != 1 || p.HeldBytes != held {
		t.Fatal(p)
	}
	put(a, "ci/a", "shared")
	put(a, "ci/b", "different")
	preview := api.RestoreRetentionRequest{Action: "preview"}
	v, err := admin.RestoreRetention(ctx, a.ID, run.PlanID, preview)
	mustV10(t, err)
	if v.Token != "" || v.Conflicts != 2 || len(v.ConflictItems) != 2 ||
		v.ConflictItems[0].Kind != "occupied" || v.ConflictItems[0].SavedSHA256 != v.ConflictItems[0].CurrentSHA256 ||
		v.ConflictItems[1].Path != "ci/b" || v.ConflictItems[1].SavedSHA256 != sha256Hex([]byte(f.namespace+"held")) ||
		v.ConflictItems[1].CurrentSHA256 != sha256Hex([]byte(f.namespace+"different")) {
		t.Fatal(v)
	}
	v, err = admin.RestoreRetention(ctx, b.ID, plan, preview)
	mustV10(t, err)
	_, err = admin.RestoreRetention(ctx, b.ID, plan, api.RestoreRetentionRequest{Action: "restore", Token: v.Token})
	mustV10(t, err)
	if p = list(nil); p.Total != 1 || p.HeldBytes != 0 || p.SharedBytes != shared+held {
		t.Fatal(p)
	}
	_, err = f.store.Pool().Exec(ctx, "UPDATE retention_run_plans SET recover_until=now()-interval '1 second' WHERE id=$1", run.PlanID)
	mustV10(t, err)
	if p = list(nil); p.Total != 0 || p.SharedBytes != 0 {
		t.Fatal(p)
	}
	// A capped sample must not change the conflict count or allow confirmation.
	for i := 0; i < 12; i++ {
		put(b, fmt.Sprintf("ci/%02d", i), "shared")
	}
	run, err = admin.RunRepositoryRetention(ctx, b.ID, api.RetentionRunRequest{DryRun: true})
	mustV10(t, err)
	_, err = admin.RunRepositoryRetention(ctx, b.ID, api.RetentionRunRequest{PlanID: run.PlanID})
	mustV10(t, err)
	for i := 11; i >= 0; i-- {
		put(b, fmt.Sprintf("ci/%02d", i), "shared")
	}
	v, err = admin.RestoreRetention(ctx, b.ID, run.PlanID, preview)
	mustV10(t, err)
	if v.Token != "" || v.Conflicts != 12 || len(v.ConflictItems) != 10 || v.ConflictItems[0].Path != "ci/00" || v.ConflictItems[9].Path != "ci/09" {
		t.Fatal(v)
	}
}
