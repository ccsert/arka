package e2e

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
)

func TestLivePackageRecovery(t *testing.T) {
	f, _, _, login := recoveryFixture(t)
	ctx := f.ctx
	admin := login("operator", domain.RoleAdmin)
	setup := func(format, prefix string) api.Repository {
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "bin-" + format, Type: "hosted", Format: format, WritePolicy: "allow_once"})
		mustV10(t, err)
		saved, err := admin.UpsertRepositoryRetention(ctx, repo.ID, api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, PathPrefix: prefix, MinSizeBytes: 1})
		mustV10(t, err)
		if !saved.RecoverySupported {
			t.Fatal(saved)
		}
		_, err = admin.SetRecoveryDays(ctx, repo.ID, api.SetRecoveryDaysRequest{ExpectedUpdatedAt: saved.UpdatedAt, Days: 5})
		mustV10(t, err)
		return repo
	}
	put := func(repo api.Repository, path, data, contentType string) {
		mustV10(t, admin.UploadAsset(ctx, repo.Name, path, strings.NewReader(data), contentType))
	}
	read := func(repo api.Repository, path string) string {
		var b bytes.Buffer
		mustV10(t, admin.DownloadAsset(ctx, repo.Name, path, &b))
		return b.String()
	}
	clean := func(repo api.Repository, count int64) string {
		plan, err := admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{DryRun: true})
		mustV10(t, err)
		if plan.DeletedAssets != count {
			t.Fatal(plan)
		}
		_, err = admin.RunRepositoryRetention(ctx, repo.ID, api.RetentionRunRequest{PlanID: plan.PlanID})
		mustV10(t, err)
		return plan.PlanID
	}
	preview := func(repo api.Repository, plan string) api.RestoreSummary {
		v, err := admin.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "preview"})
		mustV10(t, err)
		return v
	}
	restore := func(repo api.Repository, plan string, summary api.RestoreSummary) {
		if summary.Token == "" {
			t.Fatal(summary)
		}
		v, err := admin.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "restore", Token: summary.Token})
		mustV10(t, err)
		if v.RestoredAt == nil || v.Files != summary.Files {
			t.Fatal(v)
		}
	}
	t.Run("snapshot", func(t *testing.T) {
		const dir = "org/acme/demo/1.0-SNAPSHOT/"
		const name = "demo-1.0-20261221.100000-1"
		const meta = dir + "maven-metadata.xml"
		repo := setup("maven", dir)
		for _, suffix := range []string{".jar", ".pom", "-sources.jar"} {
			put(repo, dir+name+suffix, f.namespace+suffix, "application/octet-stream")
		}
		xml := `<metadata><groupId>org.acme</groupId><artifactId>demo</artifactId><version>1.0-SNAPSHOT</version></metadata>`
		put(repo, meta, xml, "application/xml")
		put(repo, meta+".sha256", sha256Hex([]byte(xml)), "text/plain")
		plan := clean(repo, 3)
		if strings.Contains(read(repo, meta), "20261221") {
			t.Fatal("deleted snapshot remains visible")
		}
		v := preview(repo, plan)
		if v.MetadataFiles != 2 || v.MetadataBytesDelta <= 0 {
			t.Fatal(v)
		}
		// The files alone fit, but the rebuilt metadata does not.
		limit := v.UsedBytes + v.Bytes
		_, err := admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{QuotaBytes: &limit})
		mustV10(t, err)
		blocked := preview(repo, plan)
		if blocked.Token != "" || blocked.MetadataBytesDelta != v.MetadataBytesDelta || blocked.Conflicts != 0 {
			t.Fatal(blocked)
		}
		_, err = admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{QuotaBytes: new(int64(0))})
		mustV10(t, err)
		v = preview(repo, plan)
		// A later build without uploaded metadata must remain the newest.
		put(repo, dir+"demo-1.0-20261222.100000-2.jar", "new build", "application/octet-stream")
		_, err = admin.RestoreRetention(ctx, repo.ID, plan, api.RestoreRetentionRequest{Action: "restore", Token: v.Token})
		expectArkaStatus(t, err, 409)
		restore(repo, plan, preview(repo, plan))
		got := read(repo, meta)
		if !strings.Contains(got, "<buildNumber>2</buildNumber>") || !strings.Contains(got, "<classifier>sources</classifier>") || !strings.Contains(got, "1.0-20261221.100000-1") || read(repo, dir+name+".jar") != f.namespace+".jar" {
			t.Fatal(got)
		}
		id, err := domain.ParseRepoID(repo.ID)
		mustV10(t, err)
		checksum, err := f.store.GetAssetByPath(ctx, id, meta+".sha256")
		mustV10(t, err)
		if checksum.SHA256 != sha256Hex([]byte(sha256Hex([]byte(got)))) {
			t.Fatal("stored checksum does not match restored index", got, checksum)
		}
		plan = clean(repo, 4)
		put(repo, meta, xml, "application/xml")
		v = preview(repo, plan)
		if v.Conflicts != 1 || v.FirstConflict != meta ||
			len(v.ConflictItems) != 1 || v.ConflictItems[0].Kind != "index_changed" ||
			v.ConflictItems[0].CurrentSHA256 != sha256Hex([]byte(xml)) || v.Token != "" || read(repo, meta) != xml {
			t.Fatal(v)
		}
	})
	t.Run("scoped-package", func(t *testing.T) {
		const pkg = "@team/demo"
		repo := setup("npm", pkg+"/-/")
		publish := func(version string) {
			doc := fmt.Sprintf(`{"name":"@team/demo","dist-tags":{"latest":"%[1]s"},"versions":{"%[1]s":{"name":"@team/demo","version":"%[1]s","license":"MIT","description":"published metadata","dist":{"tarball":"http://placeholder/demo-%[1]s.tgz"}}},"_attachments":{"demo-%[1]s.tgz":{"content_type":"application/octet-stream","data":"YXJrYQ=="}}}`, version)
			put(repo, pkg, doc, "application/json")
		}
		publish("1.0.0")
		if !strings.Contains(read(repo, pkg), "1.0.0") {
			t.Fatal("missing published package")
		}
		plan := clean(repo, 1)
		publish("2.0.0")
		if body := read(repo, pkg); strings.Contains(body, `"1.0.0":{`) || !strings.Contains(body, `"latest":"2.0.0"`) {
			t.Fatal(body)
		}
		restore(repo, plan, preview(repo, plan))
		if body := read(repo, pkg); !strings.Contains(body, `"1.0.0":{`) || !strings.Contains(body, `"latest":"2.0.0"`) {
			t.Fatal(body)
		}
		d, err := admin.PreviewDirectoryDelete(ctx, repo.ID, api.PreviewDirectoryDeleteRequest{Prefix: pkg})
		mustV10(t, err)
		if d.MatchedCount != 3 || d.RecoveryDays != 5 {
			t.Fatal(d)
		}
		_, err = admin.DeleteRepositoryDirectory(ctx, repo.ID, api.DeleteDirectoryRequest{Prefix: pkg, ConfirmPrefix: pkg, ExpectedFingerprint: d.Fingerprint, RecoveryDays: d.RecoveryDays})
		mustV10(t, err)
		history, err := admin.ListRetentionHistory(ctx, repo.ID, nil)
		mustV10(t, err)
		plan = history.Items[0].PlanID
		restore(repo, plan, preview(repo, plan))
		const archive = pkg + "/-/demo-1.0.0.tgz"
		id, err := domain.ParseRepoID(repo.ID)
		mustV10(t, err)
		a, err := f.store.GetAssetByPath(ctx, id, archive)
		mustV10(t, err)
		if a.ArtifactID == nil {
			t.Fatal(a)
		}
		art, err := f.store.GetArtifactByID(ctx, id, *a.ArtifactID)
		mustV10(t, err)
		if art.Namespace != "@team" || art.Version != "1.0.0" || !bytes.Contains(art.Attributes, []byte("published metadata")) || !bytes.Contains(art.Attributes, []byte("MIT")) || read(repo, archive) != "arka" {
			t.Fatal(art, string(art.Attributes))
		}
	})
}
