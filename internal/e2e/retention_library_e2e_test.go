package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/retention"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveRetentionLibrary(t *testing.T) {
	f := newV10Fixture(t, "arka-retention-library", raw.New())
	bus := events.NewBus()
	var alerts []spi.Event
	bus.Subscribe(func(_ context.Context, event spi.Event) {
		if event.Action == "retention.blocked" {
			alerts = append(alerts, event)
		}
	})
	svc := retention.NewService(f.store, f.store, f.store, f.kernel.ResolveBlobStore, bus)
	svc.SetSemanticRuntime(f.kernel)
	srv := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: f.kernel, Retention: svc, Enterprise: f.store, RetentionInterval: time.Hour}).Handler())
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
	_, err = member.ListRetentionHolds(f.ctx, a, nil)
	expectArkaStatus(t, err, 403)
	expectArkaStatus(t, member.ChangeRetentionHolds(f.ctx, a, api.ChangeRetentionHoldsRequest{Action: "protect", Targets: []api.RetentionHoldTarget{{Path: "ci/old", SHA256: sha256Hex([]byte("contents"))}}}), 403)
	first, err := cli.GetRepository(f.ctx, a)
	mustV10(t, err)
	second, err := cli.GetRepository(f.ctx, b)
	mustV10(t, err)
	quota := api.SetRepositoryQuotasRequest{QuotaBytes: 1 << 20, QuotaWarnPercent: 75, Targets: []api.RepositoryQuotaTarget{{RepoID: a, ExpectedUpdatedAt: first.UpdatedAt}, {RepoID: b, ExpectedUpdatedAt: second.UpdatedAt}}}
	expectArkaStatus(t, member.SetRepositoryQuotas(f.ctx, quota), 403)
	quota.QuotaBytes = 1
	expectArkaStatus(t, cli.SetRepositoryQuotas(f.ctx, quota), 409)
	quota.QuotaBytes = 1 << 20
	quota.Targets[1].ExpectedUpdatedAt = second.UpdatedAt.Add(time.Second)
	expectArkaStatus(t, cli.SetRepositoryQuotas(f.ctx, quota), 409)
	unchanged, err := cli.GetRepository(f.ctx, a)
	mustV10(t, err)
	if unchanged.QuotaBytes != first.QuotaBytes || !unchanged.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatal(unchanged)
	}
	quota.Targets[1].ExpectedUpdatedAt = second.UpdatedAt
	mustV10(t, cli.SetRepositoryQuotas(f.ctx, quota))
	expectArkaStatus(t, cli.SetRepositoryQuotas(f.ctx, quota), 409)
	for _, id := range []string{a, b} {
		saved, err := cli.GetRepository(f.ctx, id)
		mustV10(t, err)
		if saved.QuotaBytes != quota.QuotaBytes || saved.QuotaWarnPercent != 75 {
			t.Fatal(saved)
		}
	}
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
	_, err = member.EnqueueRetentionImpact(f.ctx, ci.ID, api.ChangeRetentionBindingsRequest{Action: "attach", RepoIDs: []string{a}})
	expectArkaStatus(t, err, 403)
	_, err = member.GetRetentionOverview(f.ctx, nil)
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
	archive := api.SetRetentionArchiveRequest{Archived: true}
	expectArkaStatus(t, member.SetRetentionArchive(f.ctx, next.ID, archive), 403)
	expectArkaStatus(t, cli.SetRetentionArchive(f.ctx, pin.ID, archive), 409)
	mustV10(t, cli.SetRetentionArchive(f.ctx, next.ID, archive))
	archived, err := cli.ListRetentionDefinitions(f.ctx)
	mustV10(t, err)
	if !slices.ContainsFunc(archived.Items, func(d api.RetentionDefinition) bool { return d.ID == next.ID && d.Archived && d.StateRevision == 1 }) {
		t.Fatal(archived)
	}
	change := api.ChangeRetentionBindingsRequest{RepoIDs: []string{a}, PreviousID: ci.ID, Action: "attach"}
	expectArkaStatus(t, cli.ChangeRetentionBindings(f.ctx, next.ID, change), 409)
	_, err = cli.PreviewRetentionBindings(f.ctx, next.ID, change)
	expectArkaStatus(t, err, 409)
	expectArkaStatus(t, cli.SetRetentionArchive(f.ctx, next.ID, api.SetRetentionArchiveRequest{}), 409)
	mustV10(t, cli.SetRetentionArchive(f.ctx, next.ID, api.SetRetentionArchiveRequest{ExpectedRevision: 1}))
	expectArkaStatus(t, cli.SetRetentionArchive(f.ctx, next.ID, archive), 409)
	if !slices.Equal(preview(a).DeletedPaths, []string{"ci/old", "release/old"}) {
		t.Fatal("archive or restore changed pinned rules")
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

	history, err := cli.ListRetentionHistory(f.ctx, b, nil)
	mustV10(t, err)
	if history.Total != 1 || !slices.Contains(history.Items[0].Versions, "CI v1") || history.Items[0].Scheduled || history.Items[0].PlanID != res.PlanID || history.Items[0].Files != 2 {
		t.Fatal(history)
	}
	inv := history.Items[0].Inventory
	if inv == nil || inv.BeforeFiles != 6 || inv.AfterFiles != 4 || inv.BeforeBytes-inv.AfterBytes != done.ReclaimedBytes {
		t.Fatal(inv)
	}
	page, err := cli.ListRetentionHistoryItems(f.ctx, b, res.PlanID, &client.ListRetentionHistoryItemsParams{Limit: new(1), Offset: new(1)})
	mustV10(t, err)
	if page.Total != 2 || len(page.Items) != 1 || !slices.Equal(page.Items[0].Policies, done.Candidates[1].Policies) || page.Items[0].Path != done.Candidates[1].Path {
		t.Fatal(page)
	}
	_, err = cli.ListRetentionHistoryItems(f.ctx, a, res.PlanID, nil)
	expectArkaStatus(t, err, 404)
	_, err = member.ListRetentionHistory(f.ctx, b, nil)
	expectArkaStatus(t, err, 403)
	_, err = member.ListRetentionHistoryItems(f.ctx, b, res.PlanID, nil)
	expectArkaStatus(t, err, 403)

	// Avoid racing an hour boundary on a slow CI worker.
	zone := "UTC"
	if time.Now().UTC().Minute() >= 40 {
		zone = "Asia/Kolkata"
	}
	loc, err := time.LoadLocation(zone)
	mustV10(t, err)
	limits := api.RetentionSchedule{Hour: time.Now().In(loc).Hour(), Zone: zone, MaxFiles: 1, MaxBytes: 100000, MaxPercent: 10}
	daily := func(repo string) api.SetRetentionScheduleRequest {
		policy, err := cli.GetRepositoryRetention(f.ctx, repo)
		mustV10(t, err)
		return api.SetRetentionScheduleRequest{ExpectedUpdatedAt: policy.UpdatedAt, PlanID: preview(repo).PlanID, Schedule: &limits, Mode: "daily"}
	}
	settings := daily(a)
	_, err = member.SetRetentionSchedule(f.ctx, a, settings)
	expectArkaStatus(t, err, 403)
	_, err = actor("another-admin", domain.RoleAdmin).SetRetentionSchedule(f.ctx, a, settings)
	expectArkaStatus(t, err, 409)
	limits.Zone = "Local"
	_, err = cli.SetRetentionSchedule(f.ctx, a, settings)
	expectArkaStatus(t, err, 400)
	limits.Zone = zone
	enabled, err := cli.SetRetentionSchedule(f.ctx, a, settings)
	mustV10(t, err)
	if enabled.ManualOnly || enabled.Schedule == nil || *enabled.Schedule != limits {
		t.Fatal(enabled)
	}
	_, err = cli.SetRetentionSchedule(f.ctx, a, settings)
	expectArkaStatus(t, err, 409)
	_, err = cli.RunRepositoryRetention(f.ctx, a, api.RetentionRunRequest{PlanID: settings.PlanID})
	expectArkaStatus(t, err, 409)
	system := domain.Principal{Authenticated: true, Role: domain.RoleAdmin, Username: "system"}
	jobFor := func(repo string) domain.AsyncJob {
		mustV10(t, f.store.EnqueueDailyRetention(f.ctx))
		mustV10(t, f.store.EnqueueDailyRetention(f.ctx))
		id, err := domain.ParseRepoID(repo)
		mustV10(t, err)
		jobs, total, err := f.store.ListAsyncJobs(f.ctx, domain.AsyncJobFilter{Kind: domain.JobKindRetentionRun, RepoID: &id})
		mustV10(t, err)
		if total != 1 {
			t.Fatalf("daily job count=%d", total)
		}
		return jobs[0]
	}
	run := func(job domain.AsyncJob) (domain.RetentionRunResult, error) {
		var payload spi.MaintenanceJobPayload
		mustV10(t, json.Unmarshal(job.Payload, &payload))
		return svc.RunScheduled(f.ctx, system, job, *payload.ScheduledPolicyVersion)
	}
	blocked := jobFor(a)
	for range 2 {
		if _, err = run(blocked); !domain.IsCode(err, domain.ErrCodeConflict) {
			t.Fatalf("expected blocked schedule: %v", err)
		}
	}
	if len(alerts) != 1 {
		t.Fatal(alerts)
	}
	var alarm spi.RetentionBlockedEvent
	mustV10(t, json.Unmarshal(alerts[0].Detail, &alarm))
	if alarm.Paused || alarm.CandidateFiles != 1 || alarm.Reason != "percent" || alarm.PlanID != blocked.ID.String() {
		t.Fatal(alarm)
	}
	if preview(a).DeletedAssets != 1 {
		t.Fatal("blocked plan changed assets")
	}
	history, err = cli.ListRetentionHistory(f.ctx, a, nil)
	mustV10(t, err)
	if history.Total != 1 || !history.Items[0].Scheduled || history.Items[0].BlockedBy != "percent" || history.Items[0].Limits == nil || history.Items[0].RepositoryFiles != 6 {
		t.Fatal(history)
	}
	overview, err := cli.GetRetentionOverview(f.ctx, &client.GetRetentionOverviewParams{Limit: new(1)})
	mustV10(t, err)
	if overview.Total != 2 || len(overview.Items) != 1 || overview.Items[0].RepoID != b || overview.Totals.Blocked != 1 || overview.Totals.Completed != 1 || overview.Totals.RemovedBytes != done.ReclaimedBytes || overview.Totals.RemovedFiles != 2 {
		t.Fatal(overview)
	}
	empty, err := cli.GetRetentionOverview(f.ctx, &client.GetRetentionOverviewParams{Offset: new(2)})
	mustV10(t, err)
	if empty.Total != 2 || len(empty.Items) != 0 || empty.Totals != overview.Totals {
		t.Fatal(empty)
	}
	// A pre-upgrade receipt has no inventory or projected counters.
	_, err = f.store.Pool().Exec(f.ctx, `UPDATE retention_run_plans SET blocked=NULL,removed_files=NULL,removed_bytes=NULL,
 result=result-'Inventory' WHERE id=$1`, res.PlanID)
	mustV10(t, err)
	legacy, err := cli.GetRetentionOverview(f.ctx, nil)
	mustV10(t, err)
	if legacy.Totals != overview.Totals {
		t.Fatal(legacy)
	}
	oldHistory, err := cli.ListRetentionHistory(f.ctx, b, nil)
	mustV10(t, err)
	if oldHistory.Items[0].Inventory != nil {
		t.Fatal(oldHistory)
	}
	paused, err := cli.SetRetentionSchedule(f.ctx, a, api.SetRetentionScheduleRequest{Mode: "manual", ExpectedUpdatedAt: enabled.UpdatedAt})
	mustV10(t, err)
	if !paused.ManualOnly || paused.Schedule != nil {
		t.Fatal(paused)
	}
	limits.MaxPercent = 100
	_, err = cli.SetRetentionSchedule(f.ctx, a, daily(a))
	mustV10(t, err)
	if jobFor(a).ID != blocked.ID {
		t.Fatal("resuming must not bypass the daily claim")
	}
	mustV10(t, attach(publish("new-protection", "ci/", 0, 0), a))
	paused, err = cli.GetRepositoryRetention(f.ctx, a)
	mustV10(t, err)
	if !paused.ManualOnly || paused.Schedule != nil {
		t.Fatal("rebinding must disarm automatic deletion")
	}
	mustV10(t, attach(ci, b))
	payload := []byte(f.namespace + "library-b")
	mustV10(t, cli.UploadAsset(f.ctx, "library-b", "ci/later", bytes.NewReader(payload), ""))
	_, err = cli.SetRetentionSchedule(f.ctx, b, daily(b))
	mustV10(t, err)
	job := jobFor(b)
	// Simulate an administrator taking the repository offline between
	// evaluation and the publication transaction.
	setOnline := func(online bool) {
		_, err := f.store.Pool().Exec(f.ctx, "UPDATE repositories SET online=$2,updated_at=clock_timestamp() WHERE id=$1", b, online)
		mustV10(t, err)
	}
	svc.SetSemanticRuntime(&beforeRetentionPublication{Kernel: f.kernel, before: func() { setOnline(false) }})
	if _, err = run(job); !domain.IsCode(err, domain.ErrCodeConflict) {
		t.Fatalf("scheduled cleanup committed after taking repository offline: %v", err)
	}
	svc.SetSemanticRuntime(f.kernel)
	setOnline(true)
	if _, err = f.store.GetAssetByPath(f.ctx, *job.RepoID, "ci/later"); err != nil {
		t.Fatal("file lost during offline transition", err)
	}
	for range 2 {
		result, err := run(job)
		mustV10(t, err)
		if result.DeletedAssets != 1 || result.DryRun {
			t.Fatal(result)
		}
	}
	history, err = cli.ListRetentionHistory(f.ctx, b, nil)
	mustV10(t, err)
	if history.Total != 2 || !history.Items[0].Scheduled || history.Items[0].BlockedBy != "" || history.Items[0].Files != 1 || preview(b).DeletedAssets != 0 {
		t.Fatal(history)
	}

	local, err := cli.GetRepositoryRetention(f.ctx, c)
	mustV10(t, err)
	_, err = cli.UpsertRepositoryRetention(f.ctx, c, api.UpsertRetentionPolicyRequest{ExpectedUpdatedAt: &local.UpdatedAt, MaxAgeDays: 30})
	mustV10(t, err)
	mustV10(t, attach(ci, c))
	armed, err := cli.SetRetentionSchedule(f.ctx, c, daily(c))
	mustV10(t, err)
	pending := jobFor(c)
	_, err = cli.SetRetentionSchedule(f.ctx, c, api.SetRetentionScheduleRequest{Mode: "manual", ExpectedUpdatedAt: armed.UpdatedAt})
	mustV10(t, err)
	if _, err = run(pending); !domain.IsCode(err, domain.ErrCodeConflict) || preview(c).DeletedAssets != 1 {
		t.Fatalf("paused job was not rejected: %v", err)
	}
	d, err := cli.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "auto-pause", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	for _, path := range []string{"ci/one", "ci/two"} {
		mustV10(t, cli.UploadAsset(f.ctx, d.Name, path, bytes.NewReader(payload), ""))
	}
	mustV10(t, attach(ci, d.ID))
	limits.MaxPercent = 10
	limits.PauseOnBlock = true
	enabled, err = cli.SetRetentionSchedule(f.ctx, d.ID, daily(d.ID))
	mustV10(t, err)
	job = jobFor(d.ID)
	for range 2 {
		if _, err = run(job); !domain.IsCode(err, domain.ErrCodeConflict) {
			t.Fatal(err)
		}
	}
	if len(alerts) != 2 {
		t.Fatal(alerts)
	}
	mustV10(t, json.Unmarshal(alerts[1].Detail, &alarm))
	if !alarm.Paused || alarm.RepoName != d.Name || alarm.RepositoryFiles != 2 || alarm.CandidateFiles != 1 || alerts[1].Outcome != "denied" {
		t.Fatal(alarm)
	}
	paused, err = cli.GetRepositoryRetention(f.ctx, d.ID)
	mustV10(t, err)
	if !paused.ManualOnly || paused.Schedule != nil || !paused.UpdatedAt.After(enabled.UpdatedAt) || preview(d.ID).DeletedAssets != 1 {
		t.Fatal(paused)
	}
	history, err = cli.ListRetentionHistory(f.ctx, d.ID, nil)
	mustV10(t, err)
	if history.Total != 1 || history.Items[0].Limits == nil || !history.Items[0].Limits.PauseOnBlock {
		t.Fatal(history)
	}
	_, err = cli.SetRetentionSchedule(f.ctx, d.ID, daily(d.ID))
	mustV10(t, err)
	if jobFor(d.ID).ID != job.ID {
		t.Fatal("new daily claim after automatic pause")
	}
}

type beforeRetentionPublication struct {
	*core.Kernel
	before func()
}

func (r *beforeRetentionPublication) WithPreparedPublication(ctx context.Context, id domain.RepoID, req []spi.PutAssetRequest, check, finalize func(context.Context) error) error {
	r.before()
	return r.Kernel.WithPreparedPublication(ctx, id, req, check, finalize)
}
