package e2e

import (
	"fmt"
	"testing"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveRepositoryGrantBatchAndReportCatalog(t *testing.T) {
	f := newOperationsFixture(t)
	c, ctx := f.auth, f.ctx
	user, err := c.CreateUser(ctx, api.CreateUserRequest{Username: "reports-reader", Role: "member", Password: "reports-test-pass"})
	mustOperations(t, err)
	login, err := c.Login(ctx, api.LoginRequest{Username: user.Username, Password: "reports-test-pass"})
	mustOperations(t, err)
	member := client.New(c.BaseURL, login.Token)
	create := func(name string) api.Repository {
		r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: "raw"})
		mustOperations(t, err)
		return r
	}
	a, b := create("batch-first"), create("batch-second")
	for _, path := range []string{"ci/old/index.html", "ci/new/index.html", "ci/top.HTM", "ci/not.html.txt", "hidden/index.html", "ci-alt/index.html"} {
		if f.put(t, a.Name, path, []byte("<p>"+path+"</p>"), "text/html") != 201 {
			t.Fatal(path)
		}
	}
	req := api.RepositoryGrantBatchRequest{Mode: "preview", UserID: user.ID, Permission: "read", PathPrefix: "ci/", Targets: []api.GrantBatchTarget{{RepoID: b.ID}, {RepoID: a.ID}}}
	_, err = member.BatchRepositoryGrants(ctx, req)
	expectArkaStatus(t, err, 403)
	_, err = member.ReviewAssets(ctx, &client.ReviewAssetsParams{View: "large"})
	expectArkaStatus(t, err, 403)
	_, err = member.ReviewAssetSpace(ctx, api.ReviewSpaceRequest{Targets: []api.ReviewSpaceTarget{{RepoID: a.ID, Path: "ci/top.HTM", SHA256: sha256Hex([]byte("unknown"))}}})
	expectArkaStatus(t, err, 403)
	bad := req
	bad.Permission = "admin"
	_, err = c.BatchRepositoryGrants(ctx, bad)
	expectArkaStatus(t, err, 400)
	bad = req
	bad.PathPrefix = "../"
	_, err = c.BatchRepositoryGrants(ctx, bad)
	expectArkaStatus(t, err, 400)
	bad = req
	bad.Mode = "apply"
	_, err = c.BatchRepositoryGrants(ctx, bad)
	expectArkaStatus(t, err, 400)
	review := func(in api.RepositoryGrantBatchRequest) api.RepositoryGrantBatchRequest {
		t.Helper()
		in.Mode = "preview"
		page, err := c.BatchRepositoryGrants(ctx, in)
		mustOperations(t, err)
		if page.Total != 2 || page.Changed != 2 {
			t.Fatal(page)
		}
		in.Mode = "apply"
		in.Targets = nil
		for _, row := range page.Items {
			in.Targets = append(in.Targets, api.GrantBatchTarget{RepoID: row.RepoID, Before: row.Before, GrantID: row.GrantID})
		}
		return in
	}
	add := review(req)
	grants, err := c.ListRepositoryGrants(ctx, a.ID)
	mustOperations(t, err)
	if grants.Total != 0 {
		t.Fatal("preview wrote a grant")
	}
	_, err = c.BatchRepositoryGrants(ctx, add)
	mustOperations(t, err)
	_, err = c.BatchRepositoryGrants(ctx, add)
	expectArkaStatus(t, err, 409)
	reports, err := member.ListRepositoryReports(ctx, a.ID, &client.ListRepositoryReportsParams{Limit: new(1)})
	mustOperations(t, err)
	if reports.Total != 3 || len(reports.Items) != 1 || reports.Items[0].Path != "ci/top.HTM" {
		t.Fatal(reports)
	}
	history, err := member.ListRepositoryReports(ctx, a.ID, &client.ListRepositoryReportsParams{Filename: new("index.html"), Q: new("CI/"), Limit: new(1), Offset: new(1)})
	mustOperations(t, err)
	if history.Total != 2 || history.Items[0].Path != "ci/old/index.html" {
		t.Fatal(history)
	}
	all, err := c.ListRepositoryReports(ctx, a.ID, nil)
	mustOperations(t, err)
	if all.Total != 5 || len(all.Items) != 5 {
		t.Fatal(all)
	}
	_, err = member.GetRepositoryHTMLReport(ctx, a.ID, &client.GetRepositoryHTMLReportParams{Path: "hidden/index.html"})
	expectArkaStatus(t, err, 403)
	req.Permission = "write"
	stale := review(req)
	_, err = c.UpsertRepositoryGrant(ctx, b.ID, api.UpsertGrantRequest{UserID: user.ID, PathPrefix: "ci/", Permission: "write"})
	mustOperations(t, err)
	_, err = c.BatchRepositoryGrants(ctx, stale)
	expectArkaStatus(t, err, 409)
	grants, err = c.ListRepositoryGrants(ctx, a.ID)
	mustOperations(t, err)
	if grants.Items[0].Permission != "read" {
		t.Fatal("partial grant change", grants)
	}
	team, err := c.CreateTeam(ctx, api.CreateTeamRequest{Name: "report-team-" + a.ID, Role: "member"})
	mustOperations(t, err)
	mustOperations(t, c.AddTeamMember(ctx, team.ID, user.ID))
	teamReq := req
	teamReq.UserID, teamReq.TeamID, teamReq.PathPrefix, teamReq.Permission = "", team.ID, "ci/new/", "read"
	_, err = c.BatchRepositoryGrants(ctx, review(teamReq))
	mustOperations(t, err)
	selector, err := c.CreateContentSelector(ctx, api.ContentSelectorInput{Name: "reports-" + a.ID, Expression: `path == '/ci/top.HTM'`})
	mustOperations(t, err)
	_, err = c.UpsertRepositoryGrant(ctx, a.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "read", PathPrefix: "ci/", SelectorID: selector.ID})
	mustOperations(t, err)
	req.Permission = "none"
	_, err = c.BatchRepositoryGrants(ctx, review(req))
	mustOperations(t, err)
	remaining, err := member.ListRepositoryReports(ctx, a.ID, nil)
	mustOperations(t, err)
	if remaining.Total != 2 || remaining.Items[0].Path != "ci/top.HTM" || remaining.Items[1].Path != "ci/new/index.html" {
		t.Fatal(remaining)
	}
	_, err = member.GetRepositoryHTMLReport(ctx, a.ID, &client.GetRepositoryHTMLReportParams{Path: "ci/old/index.html"})
	expectArkaStatus(t, err, 403)
	grantPage, err := c.ListRepositoryGrants(ctx, a.ID)
	mustOperations(t, err)
	if grantPage.Total != 2 {
		t.Fatal(grantPage)
	}
	// Changing an existing exact team assignment is reflected by the next preview.
	teamReq.Permission = "write"
	changeTeam := review(teamReq)
	_, err = c.BatchRepositoryGrants(ctx, changeTeam)
	mustOperations(t, err)
	repeat, err := c.BatchRepositoryGrants(ctx, teamReq)
	mustOperations(t, err)
	if repeat.Changed != 0 {
		t.Fatal(repeat)
	}
	bookmarks, err := member.ListRepositoryReports(ctx, a.ID, &client.ListRepositoryReportsParams{Paths: []string{"hidden/index.html", "ci/top.HTM", "ci/old/index.html"}})
	mustOperations(t, err)
	if bookmarks.Total != 1 || bookmarks.Items[0].Path != "ci/top.HTM" {
		t.Fatal(bookmarks)
	}
	_, err = member.GetUserRepositoryAccess(ctx, user.ID, nil)
	expectArkaStatus(t, err, 403)
	_, err = c.GetUserRepositoryAccess(ctx, user.ID, &client.GetUserRepositoryAccessParams{Path: new("../private")})
	expectArkaStatus(t, err, 400)
	check := func(path string) api.UserRepositoryAccessList {
		t.Helper()
		page, err := c.GetUserRepositoryAccess(ctx, user.ID, &client.GetUserRepositoryAccessParams{Path: new(path), Q: &a.Name})
		mustOperations(t, err)
		return page
	}
	if page := check(""); page.Total != 1 || len(page.Items[0].Sources) != 2 {
		t.Fatal(page)
	}
	if page := check("ci/top.HTM"); page.Total != 1 || len(page.Items[0].Sources) != 1 || page.Items[0].Sources[0].Selector == "" || page.Items[0].Sources[0].GrantID == "" || page.Items[0].Sources[0].SelectorID == "" || page.Items[0].Writable {
		t.Fatal(page)
	}
	if page := check("ci/new/index.html"); page.Total != 1 || len(page.Items[0].Sources) != 1 || page.Items[0].Sources[0].Team != team.Name || !page.Items[0].Writable {
		t.Fatal(page)
	}
	if page := check("ci/old/index.html"); page.Total != 0 {
		t.Fatal(page)
	}
	_, err = c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "batch-public", Format: "raw", Type: "hosted", AnonymousRead: true})
	mustOperations(t, err)
	public, err := c.GetUserRepositoryAccess(ctx, user.ID, &client.GetUserRepositoryAccessParams{Q: new("batch-"), Limit: new(1), Offset: new(1)})
	mustOperations(t, err)
	if public.Total != 3 || len(public.Items) != 1 || public.Items[0].Sources[0].Kind != "anonymous" {
		t.Fatal(public)
	}
	assigned, err := c.GetUserRepositoryAccess(ctx, user.ID, &client.GetUserRepositoryAccessParams{Q: new("batch-"), AssignedOnly: new(true), Limit: new(1)})
	mustOperations(t, err)
	if assigned.Total != 2 || assigned.PublicOnly != 1 || len(assigned.Items) != 1 {
		t.Fatal(assigned)
	}
	admins, err := c.CreateTeam(ctx, api.CreateTeamRequest{Name: "report-admins-" + a.ID, Role: "admin"})
	mustOperations(t, err)
	mustOperations(t, c.AddTeamMember(ctx, admins.ID, user.ID))
	if page := check("ci/old/index.html"); page.Total != 1 || page.Items[0].Sources[0].Kind != "teamAdmin" {
		t.Fatal(page)
	}
	_, err = c.UpdateUser(ctx, user.ID, api.UpdateUserRequest{Disabled: new(true)})
	mustOperations(t, err)
	if page := check(""); page.Total != 0 || !page.Disabled {
		t.Fatal(page)
	}
}

func TestLiveAssetReview(t *testing.T) {
	f := newOperationsFixture(t)
	c, ctx := f.auth, f.ctx
	var ids []string
	for i := range 2 {
		r, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: fmt.Sprint("review-", i), Format: "raw", Type: "hosted"})
		mustOperations(t, err)
		ids = append(ids, r.ID)
		if f.put(t, r.Name, "ci/shared", []byte("same"), "text/plain") != 201 {
			t.Fatal(r.Name)
		}
	}
	if f.put(t, "review-0", "large", []byte("large data"), "text/plain") != 201 {
		t.Fatal("upload")
	}
	_, err := f.db.Pool().Exec(ctx, `UPDATE assets SET created_at=now()-interval '180 days',updated_at=now()-interval '120 days',last_downloaded_at=CASE WHEN path='ci/shared' THEN now()-interval '100 days' END WHERE repo_id=$1`, ids[0])
	mustOperations(t, err)
	mustOperations(t, c.ChangeRetentionHolds(ctx, ids[0], api.ChangeRetentionHoldsRequest{Action: "protect", Days: 3, Targets: []api.RetentionHoldTarget{{Path: "ci/shared", SHA256: sha256Hex([]byte("same"))}}}))
	read := func(params client.ReviewAssetsParams) api.AssetReviewList {
		t.Helper()
		out, err := c.ReviewAssets(ctx, &params)
		mustOperations(t, err)
		return out
	}
	if page := read(client.ReviewAssetsParams{View: "large", Limit: new(1)}); page.Total != 3 || page.Items[0].Path != "large" {
		t.Fatal(page)
	}
	if page := read(client.ReviewAssetsParams{View: "large", MinBytes: new(5), Offset: new(1)}); page.Total != 1 || len(page.Items) != 0 {
		t.Fatal(page)
	}
	if page := read(client.ReviewAssetsParams{View: "duplicates", RepoID: &ids[1]}); page.Total != 1 || page.Items[0].Copies != 2 || page.Items[0].Held {
		t.Fatal(page)
	}
	if page := read(client.ReviewAssetsParams{View: "idle"}); page.Total != 1 || !page.Items[0].Held || page.Items[0].LastDownloadedAt == nil {
		t.Fatal(page)
	}
	if page := read(client.ReviewAssetsParams{View: "expiring", Q: new("SHARED")}); page.Total != 1 || page.Items[0].HeldUntil == nil {
		t.Fatal(page)
	}
	if page := read(client.ReviewAssetsParams{View: "duplicates", Sha256: new(sha256Hex([]byte("same")))}); page.Total != 2 {
		t.Fatal(page)
	}
	if page := read(client.ReviewAssetsParams{View: "idle", Days: new(130)}); page.Total != 0 {
		t.Fatal(page)
	}
	export := client.ReviewAssetsParams{View: "duplicates", IncludeRevision: new(true), Limit: new(1)}
	first := read(export)
	export.Offset = new(1)
	second := read(export)
	if first.Revision == "" || first.Revision != second.Revision || first.Items[0].RepoID == second.Items[0].RepoID {
		t.Fatal(first, second)
	}
	request := api.ReviewSpaceRequest{}
	for _, item := range []api.ReviewedAsset{second.Items[0], first.Items[0]} {
		request.Targets = append(request.Targets, api.ReviewSpaceTarget{RepoID: item.RepoID, Path: item.Path, SHA256: item.SHA256, HoldRevision: item.HoldRevision})
	}
	sample := func(targets ...api.ReviewSpaceTarget) api.ReviewSpaceResult {
		t.Helper()
		page, err := c.ReviewAssetSpace(ctx, api.ReviewSpaceRequest{Targets: targets})
		mustOperations(t, err)
		return page
	}
	if one := sample(request.Targets[0]); one.Total != 1 || one.Items[0].State != "shared" || one.ExclusiveBytes != 0 || one.Items[0].References != 2 {
		t.Fatal(one)
	}
	if both := sample(request.Targets...); both.Total != 1 || both.LogicalBytes != 8 || both.RegisteredBytes != 4 || both.ExclusiveBytes != 0 || both.Items[0].State != "protected" {
		t.Fatal(both)
	}
	_, err = c.ReviewAssetSpace(ctx, api.ReviewSpaceRequest{Targets: []api.ReviewSpaceTarget{request.Targets[0], request.Targets[0]}})
	expectArkaStatus(t, err, 400)
	missing := request.Targets[0]
	missing.Path = "gone"
	_, err = c.ReviewAssetSpace(ctx, api.ReviewSpaceRequest{Targets: []api.ReviewSpaceTarget{request.Targets[1], missing}})
	expectArkaStatus(t, err, 409)
	row := read(client.ReviewAssetsParams{View: "expiring"}).Items[0]
	if row.HoldRevision < 1 {
		t.Fatal(row)
	}
	_, err = f.db.Pool().Exec(ctx, `UPDATE retention_holds SET expires_at=now()-interval '1 second' WHERE repo_id=$1`, ids[0])
	mustOperations(t, err)
	expired := read(client.ReviewAssetsParams{View: "idle"}).Items[0]
	if expired.Held || expired.HeldUntil != nil || expired.HoldRevision != row.HoldRevision || read(client.ReviewAssetsParams{View: "expiring"}).Total != 0 {
		t.Fatal(expired)
	}
	if both := sample(request.Targets...); both.Total != 1 || both.ExclusiveBytes != 4 || both.Items[0].State != "exclusive" {
		t.Fatal(both)
	}
	if after := read(export); after.Total != first.Total || after.Revision == first.Revision {
		t.Fatal(after)
	}
	pool, err := c.CreateStoragePool(ctx, api.CreateStoragePoolRequest{Name: "review-backup", Driver: "fs", RootDir: t.TempDir()})
	mustOperations(t, err)
	remote, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "other-pool", Format: "raw", Type: "hosted", PoolID: pool.ID})
	mustOperations(t, err)
	if f.put(t, remote.Name, row.Path, []byte("same"), "text/plain") != 201 {
		t.Fatal("upload to other pool")
	}
	third := api.ReviewSpaceTarget{RepoID: remote.ID, Path: row.Path, SHA256: row.SHA256}
	if all := sample(request.Targets[0], request.Targets[1], third); all.Total != 2 || all.LogicalBytes != 12 || all.RegisteredBytes != 8 || all.ExclusiveBytes != 8 {
		t.Fatal(all)
	}
	_, err = c.UpsertRepositoryRetention(ctx, remote.ID, api.UpsertRetentionPolicyRequest{Enabled: true, ManualOnly: true, MinSizeBytes: 1})
	mustOperations(t, err)
	_, err = f.db.Pool().Exec(ctx, `UPDATE retention_policies SET recovery_days=1 WHERE repo_id=$1`, remote.ID)
	mustOperations(t, err)
	if page := sample(third); page.ExclusiveBytes != 0 || page.Items[0].State != "recovery" {
		t.Fatal(page)
	}
	change := api.ChangeRetentionHoldsRequest{Action: "protect", Days: 30, Targets: []api.RetentionHoldTarget{{Path: row.Path, SHA256: row.SHA256, Revision: row.HoldRevision}}}
	mustOperations(t, c.ChangeRetentionHolds(ctx, row.RepoID, change))
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, row.RepoID, change), 409)
	_, err = c.ReviewAssetSpace(ctx, request)
	expectArkaStatus(t, err, 409)
	change.ExtendOnly = true
	change.Targets[0].Revision = read(client.ReviewAssetsParams{View: "idle"}).Items[0].HoldRevision
	change.Days = 1
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, row.RepoID, change), 409)
	change.Days = 90
	mustOperations(t, c.ChangeRetentionHolds(ctx, row.RepoID, change))
	change.Targets[0].Revision = read(client.ReviewAssetsParams{View: "idle"}).Items[0].HoldRevision
	change.Days = 0
	mustOperations(t, c.ChangeRetentionHolds(ctx, row.RepoID, change))
	change.Targets[0].Revision = read(client.ReviewAssetsParams{View: "idle"}).Items[0].HoldRevision
	change.Days = 365
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, row.RepoID, change), 409)
	change.Action, change.Days = "release", 0
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, row.RepoID, change), 400)
}

func TestLiveDuplicateSelection(t *testing.T) {
	f := newOperationsFixture(t)
	c, ctx := f.auth, f.ctx
	repo, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "duplicate-large", Type: "hosted", Format: "raw"})
	mustOperations(t, err)
	for i := 0; i < 102; i++ {
		if f.put(t, repo.Name, fmt.Sprintf("ci/%03d", i), []byte("shared"), "text/plain") != 201 {
			t.Fatal(i)
		}
	}
	if f.put(t, repo.Name, "other", []byte("shared"), "text/plain") != 201 {
		t.Fatal("unselected")
	}
	read := func() api.DuplicateSelection {
		t.Helper()
		page, err := c.ReviewAssets(ctx, &client.ReviewAssetsParams{View: "duplicates", Q: new("ci/"), IncludeRevision: new(true), Limit: new(1)})
		mustOperations(t, err)
		if page.Total != 102 || len(page.Items) != 1 || page.Revision == "" {
			t.Fatal(page)
		}
		return api.DuplicateSelection{Query: "ci/", Revision: page.Revision, Total: page.Total}
	}
	selectAll := read()
	req := api.ReviewSpaceRequest{Duplicates: &selectAll}
	result, err := c.ReviewAssetSpace(ctx, req)
	mustOperations(t, err)
	if result.Total != 1 || result.LogicalBytes != 612 || result.ExclusiveBytes != 0 || result.Items[0].Selected != 102 || result.Items[0].References != 103 || result.Repositories == nil || result.Repositories.Total != 1 {
		t.Fatal(result)
	}
	g := result.Repositories.Items[0]
	d := api.DuplicateSelection{RepoID: g.RepoID, Query: "ci/", Revision: g.Revision, Total: g.Paths}
	change := api.ChangeRetentionHoldsRequest{Action: "protect", Days: 7, ExtendOnly: true, Duplicates: &d}
	revoke := change
	revoke.Action = "release"
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, repo.ID, revoke), 400)
	mustOperations(t, c.ChangeRetentionHolds(ctx, repo.ID, change))
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, repo.ID, change), 409)
	_, err = c.ReviewAssetSpace(ctx, req)
	expectArkaStatus(t, err, 409)
	current := read()
	current.RepoID = repo.ID
	change.Duplicates = &current
	change.Days = 1
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, repo.ID, change), 409)
	if read().Revision != current.Revision {
		t.Fatal("partial hold change")
	}
	holds, err := c.ListRetentionHolds(ctx, repo.ID, nil)
	mustOperations(t, err)
	if holds.Total != 102 {
		t.Fatal(holds.Total)
	}
	if f.put(t, repo.Name, "ci/next", []byte("shared"), "text/plain") != 201 {
		t.Fatal("more")
	}
	change.Days = 30
	expectArkaStatus(t, c.ChangeRetentionHolds(ctx, repo.ID, change), 409)
}

func TestLiveDuplicateSelectionAcrossRepositories(t *testing.T) {
	f := newOperationsFixture(t)
	c, ctx := f.auth, f.ctx
	for _, name := range []string{"first-copy", "second-copy"} {
		repo, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Type: "hosted", Format: "raw"})
		mustOperations(t, err)
		for i := 0; i < 101; i++ {
			path := fmt.Sprintf("files/%03d", i)
			if f.put(t, repo.Name, path, []byte(path), "text/plain") != 201 {
				t.Fatal(name, path)
			}
		}
	}
	list, err := c.ReviewAssets(ctx, &client.ReviewAssetsParams{View: "duplicates", IncludeRevision: new(true), Limit: new(1)})
	mustOperations(t, err)
	all := api.DuplicateSelection{Revision: list.Revision, Total: list.Total}
	req := api.ReviewSpaceRequest{Duplicates: &all}
	first, err := c.ReviewAssetSpace(ctx, req)
	mustOperations(t, err)
	if list.Total != 202 || len(first.Items) != 100 || first.Repositories == nil || len(first.Repositories.Items) != 2 {
		t.Fatal("expected a full object page and two repository groups")
	}
	req.Offset = 100
	last, err := c.ReviewAssetSpace(ctx, req)
	mustOperations(t, err)
	if len(last.Items) != 1 || last.Total != 101 || last.RegisteredBytes != 909 || last.LogicalBytes != 1818 || last.ExclusiveBytes != first.ExclusiveBytes {
		t.Fatal("totals must cover both object pages", last)
	}
	for _, item := range first.Items {
		if item.SHA256 == last.Items[0].SHA256 {
			t.Fatal("overlapping object pages")
		}
	}
	for _, group := range first.Repositories.Items {
		selection := api.DuplicateSelection{RepoID: group.RepoID, Revision: group.Revision, Total: group.Paths}
		mustOperations(t, c.ChangeRetentionHolds(ctx, group.RepoID, api.ChangeRetentionHoldsRequest{
			Action: "protect", Days: 30, ExtendOnly: true, Duplicates: &selection,
		}))
		holds, err := c.ListRetentionHolds(ctx, group.RepoID, nil)
		mustOperations(t, err)
		if holds.Total != 101 {
			t.Fatal(holds.Total)
		}
	}
	_, err = c.ReviewAssetSpace(ctx, req)
	expectArkaStatus(t, err, 409)
}
