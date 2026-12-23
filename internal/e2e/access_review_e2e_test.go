package e2e

import (
	"testing"

	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveAccessReviewAndReportSettings(t *testing.T) {
	f := newOperationsFixture(t)
	c, ctx := f.auth, f.ctx
	repo, err := c.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "reports-qa", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	const home = "ci/100/index.html"
	const hidden = "hidden/index.html"
	for _, name := range []string{home, hidden, "ci/readme.txt"} {
		if f.put(t, repo.Name, name, []byte("<p>ok</p>"), "text/html") != 201 {
			t.Fatal(name)
		}
	}
	makeUser := func(name string) api.User {
		t.Helper()
		u, err := c.CreateUser(ctx, api.CreateUserRequest{Username: name, Password: "fixture-reports-password", Role: "member"})
		mustOperations(t, err)
		return u
	}
	reader, idle := makeUser("qa-reader"), makeUser("qa-idle")
	_, err = f.db.Pool().Exec(ctx, `UPDATE users SET created_at=now()-interval '120 days' WHERE username LIKE 'qa-%'`)
	mustOperations(t, err)
	login, err := c.Login(ctx, api.LoginRequest{Username: reader.Username, Password: "fixture-reports-password"})
	mustOperations(t, err)
	member := client.New(c.BaseURL, login.Token)
	team, err := c.CreateTeam(ctx, api.CreateTeamRequest{Name: "qa-" + repo.ID, Role: "member"})
	mustOperations(t, err)
	mustOperations(t, c.AddTeamMember(ctx, team.ID, reader.ID))
	_, err = c.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: reader.ID, Permission: "read", PathPrefix: "ci/"})
	mustOperations(t, err)
	_, err = c.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: reader.ID, Permission: "read", PathPrefix: "other/"})
	mustOperations(t, err)
	req := api.RepositoryGrantBatchRequest{TeamID: team.ID, Mode: "preview", Permission: "write", Targets: []api.GrantBatchTarget{{RepoID: repo.ID}}}
	preview, err := c.BatchRepositoryGrants(ctx, req)
	mustOperations(t, err)
	row := preview.Items[0]
	if row.ActiveAccounts != 1 || row.ChangedAccounts != 1 || row.RemainingAccounts != 1 || row.ImpactRevision == "" {
		t.Fatal(row)
	}
	mustOperations(t, c.AddTeamMember(ctx, team.ID, idle.ID))
	req.Mode = "apply"
	req.Targets[0].Before = "none"
	req.Targets[0].ImpactRevision = row.ImpactRevision
	_, err = c.BatchRepositoryGrants(ctx, req)
	expectArkaStatus(t, err, 409)
	mustOperations(t, c.RemoveTeamMember(ctx, team.ID, idle.ID))
	result, err := c.BatchRepositoryGrants(ctx, req)
	mustOperations(t, err)
	review := func(kind string, offset int) api.AccessReviewList {
		t.Helper()
		page, err := c.ReviewAccess(ctx, &client.ReviewAccessParams{Kind: kind, Offset: &offset})
		mustOperations(t, err)
		return page
	}
	if page := review("broad", 0); page.Total != 1 || page.Items[0].TeamID != team.ID {
		t.Fatal(page)
	}
	if page := review("redundant", 0); page.Total != 2 || page.Items[0].Reason != "team" {
		t.Fatal(page)
	}
	if page := review("redundant", 5); page.Total != 2 || len(page.Items) != 0 {
		t.Fatal(page)
	}
	selector, err := c.CreateContentSelector(ctx, api.ContentSelectorInput{Name: "scope-" + repo.ID, Expression: `path == '/ci/100/index.html'`})
	mustOperations(t, err)
	scoped, err := c.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: reader.ID, Permission: "read", PathPrefix: "ci/", SelectorID: selector.ID})
	mustOperations(t, err)
	found := false
	for _, item := range review("redundant", 0).Items {
		if item.GrantID == scoped.ID && item.SelectorID == selector.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("review did not identify selector grant")
	}
	remove := api.RepositoryGrantBatchRequest{UserID: reader.ID, SelectorID: selector.ID, Mode: "preview", Permission: "none", PathPrefix: "ci/", Targets: []api.GrantBatchTarget{{RepoID: repo.ID}}}
	plan, err := c.BatchRepositoryGrants(ctx, remove)
	mustOperations(t, err)
	target := plan.Items[0]
	if target.GrantID != scoped.ID || target.RemainingAccounts != 1 || target.ChangedAccounts != 0 {
		t.Fatal(target)
	}
	remove.Mode = "apply"
	remove.Targets[0] = api.GrantBatchTarget{RepoID: repo.ID, GrantID: target.GrantID, Before: target.Before, ImpactRevision: target.ImpactRevision}
	_, err = c.BatchRepositoryGrants(ctx, remove)
	mustOperations(t, err)
	_, err = c.BatchRepositoryGrants(ctx, remove)
	expectArkaStatus(t, err, 409)
	if page := review("redundant", 0); page.Total != 2 {
		t.Fatal(page)
	}
	if page := review("idle", 0); page.Total != 1 || page.Items[0].UserID != idle.ID || page.Items[0].LastActivity != nil {
		t.Fatal(page)
	}
	_, err = member.ReviewAccess(ctx, &client.ReviewAccessParams{Kind: "idle"})
	expectArkaStatus(t, err, 403)
	req = api.RepositoryGrantBatchRequest{UserID: reader.ID, Mode: "preview", Permission: "none", PathPrefix: "ci/", Targets: []api.GrantBatchTarget{{RepoID: repo.ID}}}
	preview, err = c.BatchRepositoryGrants(ctx, req)
	mustOperations(t, err)
	if r := preview.Items[0]; r.RemainingAccounts != 1 || r.ChangedAccounts != 0 || r.ActiveAccounts != 1 {
		t.Fatal(r)
	}
	save := api.SaveReportSettingsRequest{Home: home, Favorites: []string{home, hidden}}
	mustOperations(t, member.SaveReportSettings(ctx, repo.ID, save))
	expectArkaStatus(t, member.SaveReportSettings(ctx, repo.ID, save), 409)
	admin, err := c.GetReportSettings(ctx, repo.ID)
	mustOperations(t, err)
	if admin.Home != "" || len(admin.Favorites) != 0 {
		t.Fatal(admin)
	}
	teamHome := api.SaveTeamReportHomeRequest{TeamID: team.ID, Path: hidden}
	expectArkaStatus(t, member.SaveTeamReportHome(ctx, repo.ID, teamHome), 403)
	mustOperations(t, c.SaveTeamReportHome(ctx, repo.ID, teamHome))
	expectArkaStatus(t, c.SaveTeamReportHome(ctx, repo.ID, teamHome), 409)
	prefs := func() api.ReportSettings {
		t.Helper()
		v, err := member.GetReportSettings(ctx, repo.ID)
		mustOperations(t, err)
		return v
	}
	if v := prefs(); v.Home != home || len(v.Favorites) != 2 || v.Total != 1 || v.Items[0].Path != hidden {
		t.Fatal(v)
	}
	mustOperations(t, c.DeleteRepositoryGrant(ctx, repo.ID, result.Items[0].GrantID))
	if v := prefs(); v.Total != 0 || len(v.Favorites) != 1 || v.UnavailableFavorites != 1 || v.Home != home {
		t.Fatal(v)
	}
	save.Revision = 1
	expectArkaStatus(t, member.SaveReportSettings(ctx, repo.ID, save), 400)
	save.Favorites = []string{"ci/readme.txt"}
	expectArkaStatus(t, member.SaveReportSettings(ctx, repo.ID, save), 400)
	save.Favorites = []string{}
	mustOperations(t, member.SaveReportSettings(ctx, repo.ID, save))
	if v := prefs(); v.UnavailableFavorites != 1 || len(v.Favorites) != 0 {
		t.Fatal(v)
	}
	save.Revision, save.Prune = 2, true
	mustOperations(t, member.SaveReportSettings(ctx, repo.ID, save))
	if v := prefs(); v.UnavailableFavorites != 0 {
		t.Fatal(v)
	}
	teamHome.Path, teamHome.Revision = home, 1
	mustOperations(t, c.SaveTeamReportHome(ctx, repo.ID, teamHome))
	if v := prefs(); v.Total != 1 || v.Items[0].Path != home {
		t.Fatal(v)
	}
	mustOperations(t, c.RemoveTeamMember(ctx, team.ID, reader.ID))
	if v := prefs(); v.Total != 0 {
		t.Fatal(v)
	}
	teamHome.Path, teamHome.Revision = "", 2
	mustOperations(t, c.SaveTeamReportHome(ctx, repo.ID, teamHome))
	teamHome.Path, teamHome.Revision = home, 0
	expectArkaStatus(t, c.SaveTeamReportHome(ctx, repo.ID, teamHome), 409)
	// A recent token use counts even without a surviving login audit entry.
	token, err := member.CreateMyToken(ctx, api.CreateAPITokenRequest{Name: "qa-reader-api", Scopes: []string{"read"}})
	mustOperations(t, err)
	_, err = f.db.Pool().Exec(ctx, `UPDATE audit_events SET created_at=now()-interval '100 days' WHERE resource_id=$1 AND action='auth.login'`, reader.ID)
	mustOperations(t, err)
	if page := review("idle", 0); page.Total != 2 {
		t.Fatal(page)
	}
	_, err = client.New(c.BaseURL, token.Plaintext).GetCurrentPrincipal(ctx)
	mustOperations(t, err)
	if page := review("idle", 0); page.Total != 1 || page.Items[0].UserID != idle.ID {
		t.Fatal(page)
	}
	_, err = c.UpdateUser(ctx, idle.ID, api.UpdateUserRequest{Disabled: new(true)})
	mustOperations(t, err)
	if page := review("idle", 0); page.Total != 0 {
		t.Fatal(page)
	}
}
