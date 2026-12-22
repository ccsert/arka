package e2e

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	arkamigration "github.com/ccsert/arka/internal/migration/arka"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresAssetTreeBrowse(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	admin := f.server(t)
	ctx := f.ctx
	repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "tree", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	payload := []byte("tree fixture " + f.namespace)
	f.cleanupBlobs(t, payload)
	for _, path := range []string{
		"a.txt", "z.txt", "secret/hidden", "visible/open/one", "visible/open/two", "visible/closed/no",
		"visible-other/x", "%_folder/escaped", "ABfolder/unrelated",
	} {
		mustV10(t, admin.UploadAsset(ctx, repo.Name, path, bytes.NewReader(payload), "application/octet-stream"))
	}

	browse := func(c *client.Client, prefix, cursor string) api.AssetTreeResponse {
		t.Helper()
		out, err := c.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{
			Prefix: &prefix, Limit: new(2), Cursor: &cursor,
		})
		mustV10(t, err)
		return out
	}
	page := browse(admin, "", "")
	if page.Prefix != "" || page.TotalEntries != 7 || !page.HasMore || page.NextCursor != "d:ABfolder" ||
		!slices.Equal(page.Directories, []api.AssetTreeDirectory{{Name: "%_folder", Prefix: "%_folder/", ItemCount: 1}, {Name: "ABfolder", Prefix: "ABfolder/", ItemCount: 1}}) ||
		len(page.Files) != 0 {
		t.Fatalf("root page: %+v", page)
	}
	page = browse(admin, "", page.NextCursor)
	if page.TotalEntries != 7 || page.NextCursor != "d:visible" || len(page.Directories) != 2 || page.Directories[1].ItemCount != 3 {
		t.Fatalf("second page: %+v", page)
	}
	page = browse(admin, "", page.NextCursor)
	if page.TotalEntries != 7 || page.NextCursor != "f:a.txt" || len(page.Directories) != 1 ||
		page.Directories[0].Name != "visible-other" || len(page.Files) != 1 || page.Files[0].Path != "a.txt" {
		t.Fatalf("mixed page: %+v", page)
	}
	page = browse(admin, "", page.NextCursor)
	if page.TotalEntries != 7 || page.HasMore || page.NextCursor != "" || len(page.Files) != 1 || page.Files[0].Path != "z.txt" {
		t.Fatalf("last page: %+v", page)
	}
	page = browse(admin, "", "f:z.txt")
	if page.TotalEntries != 7 || page.HasMore || len(page.Directories)+len(page.Files) != 0 {
		t.Fatalf("after last entry: %+v", page)
	}
	page = browse(admin, "/visible", "")
	if page.Prefix != "visible/" || page.TotalEntries != 2 || page.HasMore || !slices.Equal(page.Directories, []api.AssetTreeDirectory{
		{Name: "closed", Prefix: "visible/closed/", ItemCount: 1}, {Name: "open", Prefix: "visible/open/", ItemCount: 2},
	}) {
		t.Fatalf("directory prefix: %+v", page)
	}
	page = browse(admin, "/%_folder", "")
	if page.TotalEntries != 1 || len(page.Files) != 1 || page.Files[0].Path != "%_folder/escaped" {
		t.Fatalf("literal prefix: %+v", page)
	}
	page = browse(admin, "/visible/open", "")
	if page.TotalEntries != 2 || len(page.Files) != 2 || page.Files[0].Path != "visible/open/one" ||
		page.Files[1].Path != "visible/open/two" || page.Files[0].SHA256 != sha256Hex(payload) {
		t.Fatalf("tree leaves: %+v", page)
	}

	user, err := admin.CreateUser(ctx, api.CreateUserRequest{Username: "tree-member", Password: "tree-member-secret", Role: "member"})
	mustV10(t, err)
	login, err := admin.Login(ctx, api.LoginRequest{Username: user.Username, Password: "tree-member-secret"})
	mustV10(t, err)
	member := client.New(admin.BaseURL, login.Token)
	_, err = member.BrowseRepositoryTree(ctx, repo.ID, nil)
	expectArkaStatus(t, err, http.StatusForbidden)
	for _, prefix := range []string{"visible/open", "a.txt", "z.txt"} {
		_, err := admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "read", PathPrefix: prefix})
		mustV10(t, err)
	}
	page = browse(member, "", "")
	if page.TotalEntries != 3 || !page.HasMore || page.NextCursor != "f:a.txt" ||
		!slices.Equal(page.Directories, []api.AssetTreeDirectory{{Name: "visible", Prefix: "visible/", CompactPrefix: "visible/open/", ItemCount: 2}}) ||
		len(page.Files) != 1 || page.Files[0].Path != "a.txt" {
		t.Fatalf("scoped root: %+v", page)
	}
	page = browse(member, "", page.NextCursor)
	if page.TotalEntries != 3 || page.HasMore || len(page.Files) != 1 || page.Files[0].Path != "z.txt" {
		t.Fatalf("scoped cursor: %+v", page)
	}
	page = browse(member, "visible", "")
	if page.TotalEntries != 1 || !slices.Equal(page.Directories, []api.AssetTreeDirectory{{Name: "open", Prefix: "visible/open/", ItemCount: 2}}) {
		t.Fatalf("scoped directory: %+v", page)
	}
	page = browse(member, "visible/closed", "")
	if page.TotalEntries != 0 || len(page.Directories) != 0 || len(page.Files) != 0 {
		t.Fatalf("scoped hidden children: %+v", page)
	}
	_, err = member.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{Prefix: new("visible/../secret")})
	expectArkaStatus(t, err, http.StatusBadRequest)
	_, err = member.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{Cursor: new("bad")})
	expectArkaStatus(t, err, http.StatusBadRequest)

	for _, c := range []*client.Client{admin, member} {
		assets, err := c.ListRepositoryAssets(ctx, repo.ID, &client.ListRepositoryAssetsParams{Limit: new(1), Offset: new(1)})
		mustV10(t, err)
		firstAssets, err := c.ListRepositoryAssets(ctx, repo.ID, &client.ListRepositoryAssetsParams{Limit: new(1)})
		mustV10(t, err)
		artifacts, err := c.ListRepositoryArtifacts(ctx, repo.ID, &client.ListRepositoryArtifactsParams{Limit: new(1), Offset: new(1)})
		mustV10(t, err)
		first, err := c.ListRepositoryArtifacts(ctx, repo.ID, &client.ListRepositoryArtifactsParams{Limit: new(1)})
		mustV10(t, err)
		total := int64(9)
		if c == member {
			total = 4
		}
		if assets.Total != total || artifacts.Total != total || len(assets.Items) != 1 || len(firstAssets.Items) != 1 ||
			assets.Items[0].Path == firstAssets.Items[0].Path || len(artifacts.Items) != 1 ||
			len(first.Items) != 1 || artifacts.Items[0].ID == first.Items[0].ID {
			t.Fatalf("offset pagination: %+v %+v", assets, artifacts)
		}
	}
}

func expectArkaStatus(t *testing.T, err error, status int) {
	t.Helper()
	var problem *client.APIError
	if !errors.As(err, &problem) || problem.Status != status || problem.RequestID == "" {
		t.Fatalf("expected HTTP %d with request ID, got %v", status, err)
	}
}

func TestLivePostgresArkaRemoteMigration(t *testing.T) {
	origin := newV10Fixture(t, "arka-tree-origin-test")
	target := newV10Fixture(t, "arka-tree-target-test")
	sourceAdmin, targetAdmin := origin.server(t), target.server(t)
	target.kernel.MigrationDrivers().MustRegister(arkamigration.New())
	ctx := target.ctx

	_, err := client.New(targetAdmin.BaseURL, "").ListMigrationDrivers(ctx)
	expectArkaStatus(t, err, http.StatusUnauthorized)
	drivers, err := targetAdmin.ListMigrationDrivers(ctx)
	mustV10(t, err)
	wantDrivers := []api.MigrationDriver{
		{Driver: "arka", DisplayName: "Arka Remote Registry"},
		{Driver: "artifactory", DisplayName: "JFrog Artifactory"},
		{Driver: "harbor", DisplayName: "Harbor"},
		{Driver: "nexus3", DisplayName: "Sonatype Nexus Repository 3"},
	}
	if drivers.Total != len(wantDrivers) || !slices.Equal(drivers.Items, wantDrivers) {
		t.Fatalf("migration drivers: %+v", drivers)
	}
	defaultSource, err := targetAdmin.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{Name: "default", BaseURL: sourceAdmin.BaseURL})
	mustV10(t, err)
	if defaultSource.Driver != "nexus3" {
		t.Fatalf("default driver: %+v", defaultSource)
	}

	a, err := sourceAdmin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "origin-hosted", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	upstreamURL := "https://example.invalid/upstream"
	proxy, err := sourceAdmin.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "origin-proxy", Format: "raw", Type: "proxy", Upstream: &api.UpstreamConfigInput{URL: upstreamURL},
	})
	mustV10(t, err)
	group, err := sourceAdmin.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "origin-group", Format: "raw", Type: "group", MemberIDs: []string{proxy.ID, a.ID},
	})
	mustV10(t, err)
	payloads := [][]byte{[]byte("migration a " + origin.namespace), []byte("migration b " + origin.namespace)}
	origin.cleanupBlobs(t, payloads...)
	target.cleanupBlobs(t, payloads...)
	mustV10(t, sourceAdmin.UploadAsset(ctx, a.Name, "example/first file.txt", bytes.NewReader(payloads[0]), "text/plain"))
	mustV10(t, sourceAdmin.UploadAsset(ctx, a.Name, "last.bin", bytes.NewReader(payloads[1]), "application/octet-stream"))

	source, err := targetAdmin.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{
		Name: "real-arka", Driver: "arka", BaseURL: sourceAdmin.BaseURL, BearerToken: sourceAdmin.Token,
	})
	mustV10(t, err)
	probe, err := targetAdmin.TestMigrationSource(ctx, source.ID)
	mustV10(t, err)
	if !probe.OK {
		t.Fatalf("connection probe: %+v", probe)
	}
	report, err := targetAdmin.PreflightMigrationSource(ctx, source.ID)
	mustV10(t, err)
	if !report.Reachable || report.Server != "Arka" || report.Version == "" || !report.RepositorySettingsReadable ||
		report.HostedCount != 1 || report.ProxyCount != 1 || report.GroupCount != 1 {
		t.Fatalf("preflight: %+v", report)
	}
	discovered, err := targetAdmin.DiscoverMigrationSourceRepositories(ctx, source.ID)
	mustV10(t, err)
	if discovered.Total != 3 || len(discovered.Items) != 3 || discovered.Items[0].Type != "group" ||
		discovered.Items[2].Type != "proxy" || !discovered.Items[1].Supported {
		t.Fatalf("discovery: %+v", discovered)
	}
	provision := api.ProvisionFromSourceRequest{Mode: "preserve_topology", NamePrefix: "destination-"}
	provisioned, err := targetAdmin.ProvisionFromMigrationSource(ctx, source.ID, provision)
	mustV10(t, err)
	if provisioned.Created != 3 || provisioned.Failed != 0 {
		t.Fatalf("provision: %+v", provisioned)
	}
	ids := make(map[string]string)
	for _, item := range provisioned.Items {
		ids[item.SourceRepoName] = item.RepoID
	}
	targetGroup, err := targetAdmin.GetRepository(ctx, ids[group.Name])
	mustV10(t, err)
	targetProxy, err := targetAdmin.GetRepository(ctx, ids[proxy.Name])
	mustV10(t, err)
	if !slices.Equal(targetGroup.MemberIDs, []string{ids[proxy.Name], ids[a.Name]}) || targetProxy.Upstream == nil || targetProxy.Upstream.URL != upstreamURL {
		t.Fatalf("provisioned topology: %+v %+v", targetGroup, targetProxy)
	}
	repeated, err := targetAdmin.ProvisionFromMigrationSource(ctx, source.ID, provision)
	mustV10(t, err)
	if repeated.Created != 0 || repeated.Skipped != 3 {
		t.Fatalf("repeated provisioning: %+v", repeated)
	}
	for _, wantImported := range []int64{2, 0} {
		job, err := targetAdmin.StartMigrationJob(ctx, api.StartMigrationJobRequest{SourceID: source.ID, SourceRepoName: a.Name, TargetRepoID: ids[a.Name]})
		mustV10(t, err)
		result := waitForMigrationJob(t, ctx, targetAdmin, job.ID)
		if result.Status != "completed" || result.ImportedCount != wantImported || result.SkippedCount != 2-wantImported || result.FailedCount != 0 {
			t.Fatalf("migration job: %+v", result)
		}
	}
	parity, err := targetAdmin.VerifyMigrationParity(ctx, source.ID, api.VerifyMigrationRequest{
		SourceRepoName: a.Name, TargetRepoID: ids[a.Name], ShadowReadSample: 2, AllowExtraInArka: new(false),
	})
	mustV10(t, err)
	if !parity.ReadyForCutover || parity.Matched != 2 || parity.ShadowReadPassed != 2 || parity.ExtraInArkaCount != 0 {
		t.Fatalf("strict parity: %+v", parity)
	}
}

func TestLivePostgresGroupMemberReorder(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	admin := f.server(t)
	ctx := f.ctx
	a, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "priority-a", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	b, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "priority-b", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	group, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "priority-group", Format: "raw", Type: "group", MemberIDs: []string{a.ID, b.ID},
	})
	mustV10(t, err)
	path := "same-path.txt"
	contentA, contentB := "first "+f.namespace, "second "+f.namespace
	f.cleanupBlobs(t, []byte(contentA), []byte(contentB))
	mustV10(t, admin.UploadAsset(ctx, a.Name, path, strings.NewReader(contentA), "text/plain"))
	mustV10(t, admin.UploadAsset(ctx, b.Name, path, strings.NewReader(contentB), "text/plain"))
	checkDownload := func(expected string) {
		t.Helper()
		var body bytes.Buffer
		mustV10(t, admin.DownloadAsset(ctx, group.Name, path, &body))
		if body.String() != expected {
			t.Fatalf("group GET returned %q, want %q", body.String(), expected)
		}
	}
	checkDownload(contentA)
	want := []string{b.ID, a.ID}
	updated, err := admin.UpdateRepository(ctx, group.ID, api.UpdateRepositoryRequest{MemberIDs: want})
	mustV10(t, err)
	if !slices.Equal(updated.MemberIDs, want) {
		t.Fatalf("PATCH order: %v", updated.MemberIDs)
	}
	checkDownload(contentB)
	groupID, err := domain.ParseRepoID(group.ID)
	mustV10(t, err)
	var positions []int32
	mustV10(t, f.store.Pool().QueryRow(ctx, `
		SELECT array_agg(position ORDER BY position) FROM group_members WHERE group_id = $1
	`, groupID).Scan(&positions))
	if !slices.Equal(positions, []int32{0, 1}) {
		t.Fatalf("persisted member positions: %v", positions)
	}
	updated, err = admin.UpdateRepository(ctx, group.ID, api.UpdateRepositoryRequest{Description: new("Updated description")})
	mustV10(t, err)
	persisted, err := admin.GetRepository(ctx, group.ID)
	mustV10(t, err)
	if !slices.Equal(updated.MemberIDs, want) || !slices.Equal(persisted.MemberIDs, want) {
		t.Fatalf("persisted order: %v, PATCH response %v", persisted.MemberIDs, updated.MemberIDs)
	}
	mismatch, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "priority-maven", Format: "maven", Type: "hosted"})
	mustV10(t, err)
	nested, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "priority-nested", Format: "raw", Type: "group", MemberIDs: []string{a.ID}})
	mustV10(t, err)
	_, err = admin.UpdateRepository(ctx, group.ID, api.UpdateRepositoryRequest{MemberIDs: []string{nested.ID, b.ID}})
	mustV10(t, err)
	checkDownload(contentA)
	_, err = admin.UpdateRepository(ctx, nested.ID, api.UpdateRepositoryRequest{MemberIDs: []string{group.ID}})
	expectArkaStatus(t, err, http.StatusBadRequest)
	_, err = admin.UpdateRepository(ctx, group.ID, api.UpdateRepositoryRequest{MemberIDs: want})
	mustV10(t, err)
	for _, bad := range [][]string{{group.ID}, {mismatch.ID}, {a.ID, a.ID}} {
		_, err := admin.UpdateRepository(ctx, group.ID, api.UpdateRepositoryRequest{MemberIDs: bad})
		expectArkaStatus(t, err, http.StatusBadRequest)
	}
	checkDownload(contentB)
}

func TestLiveSelectorSearchTreeDownloadAndDelegation(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	admin := f.server(t)
	ctx := f.ctx
	repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "selectors", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	other, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "other-scope", Format: "raw", Type: "hosted"})
	mustV10(t, err)
	body := []byte("select-" + f.namespace)
	f.cleanupBlobs(t, body)
	for _, path := range []string{"allowed/a", "allowed/b", "hidden/c"} {
		mustV10(t, admin.UploadAsset(ctx, repo.Name, path, bytes.NewReader(body), "text/plain"))
	}
	user, err := admin.CreateUser(ctx, api.CreateUserRequest{Username: "scoped", Role: "member", Password: "selector-secret"})
	mustV10(t, err)
	login, err := admin.Login(ctx, api.LoginRequest{Username: user.Username, Password: "selector-secret"})
	mustV10(t, err)
	member := client.New(admin.BaseURL, login.Token)
	selector, err := admin.CreateContentSelector(ctx, api.ContentSelectorInput{Name: "allow-team", Expression: `path =~ "/allowed/.*"`})
	mustV10(t, err)
	_, err = admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{SelectorID: selector.ID, Permission: "read", UserID: user.ID})
	mustV10(t, err)
	expectArkaStatus(t, admin.DeleteContentSelector(ctx, selector.ID), http.StatusConflict)
	results, err := member.SearchAssets(ctx, &client.SearchAssetsParams{Repo: &repo.Name, Limit: new(1), Offset: new(1)})
	mustV10(t, err)
	if results.Total != 2 || len(results.Items) != 1 || results.Items[0].Path != "allowed/b" {
		t.Fatal(results)
	}
	tree, err := member.BrowseRepositoryTree(ctx, repo.ID, nil)
	mustV10(t, err)
	if tree.TotalEntries != 1 || len(tree.Directories) != 1 || tree.Directories[0].Name != "allowed" || tree.Directories[0].ItemCount != 2 {
		t.Fatal(tree)
	}
	var out bytes.Buffer
	mustV10(t, member.DownloadAsset(ctx, repo.Name, "allowed/a", &out))
	if !bytes.Equal(out.Bytes(), body) {
		t.Fatal("download bytes")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, admin.BaseURL+"/repository/"+repo.Name+"/hidden/c", nil)
	mustV10(t, err)
	req.Header.Set("Authorization", "Bearer "+login.Token)
	resp, err := http.DefaultClient.Do(req)
	mustV10(t, err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("hidden download returned %d", resp.StatusCode)
	}
	_, err = member.PreviewContentSelector(ctx, api.SelectorPreviewRequest{SelectorID: selector.ID, RepositoryID: repo.ID})
	expectArkaStatus(t, err, http.StatusForbidden)
	team, err := admin.CreateTeam(ctx, api.CreateTeamRequest{Name: "reviewers", Capabilities: []string{domain.CapAuditRead, domain.CapSelectorManage}})
	mustV10(t, err)
	mustV10(t, admin.AddTeamMember(ctx, team.ID, user.ID))
	me, err := member.GetCurrentPrincipal(ctx)
	mustV10(t, err)
	if !slices.Contains(me.Capabilities, domain.CapAuditRead) {
		t.Fatal(me)
	}
	preview, err := member.PreviewContentSelector(ctx, api.SelectorPreviewRequest{RepositoryID: repo.ID, Expression: `path =^ "/"`})
	mustV10(t, err)
	if preview.Total != 2 || preview.Scanned != 2 || !preview.TotalExact || preview.Truncated || len(preview.Items) != 2 {
		t.Fatal(preview)
	}
	_, err = member.ListAuditEvents(ctx, nil)
	mustV10(t, err)
	_, err = member.UpdateContentSelector(ctx, selector.ID, api.ContentSelectorInput{Name: selector.Name, Expression: `path =^ "/"`})
	expectArkaStatus(t, err, http.StatusForbidden)
	_, err = admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "admin"})
	mustV10(t, err)
	updated, err := member.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{Description: new("managed")})
	mustV10(t, err)
	if updated.Description != "managed" {
		t.Fatal(updated)
	}
	_, err = member.UpdateRepository(ctx, other.ID, api.UpdateRepositoryRequest{Description: new("managed")})
	expectArkaStatus(t, err, http.StatusForbidden)
	_, err = member.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "no-create", Format: "raw", Type: "hosted"})
	expectArkaStatus(t, err, http.StatusForbidden)
	_, err = member.UpsertRepositoryGrant(ctx, other.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "admin"})
	expectArkaStatus(t, err, http.StatusForbidden)
	_, err = admin.UpdateTeam(ctx, team.ID, api.UpdateTeamRequest{Capabilities: new([]string{})})
	mustV10(t, err)
	_, err = member.ListAuditEvents(ctx, nil)
	expectArkaStatus(t, err, http.StatusForbidden)
}

func TestLiveRoutingRulesColdWarmGroupAndQuery(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	admin := f.server(t)
	ctx := f.ctx
	var requests atomic.Int64
	payload := []byte("from upstream " + f.namespace)
	hosted := []byte("from local " + f.namespace)
	f.cleanupBlobs(t, payload, hosted)
	var revoke atomic.Pointer[func()]
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/in-flight" {
			w.WriteHeader(http.StatusOK)
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			(*revoke.Load())()
		}
		_, _ = w.Write(payload)
	}))
	defer origin.Close()
	proxy, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "proxy", Type: "proxy", Format: "raw", AnonymousRead: true, Upstream: &api.UpstreamConfigInput{URL: origin.URL}})
	mustV10(t, err)
	local, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "local", Type: "hosted", Format: "raw", AnonymousRead: true})
	mustV10(t, err)
	mustV10(t, admin.UploadAsset(ctx, local.Name, "warm", bytes.NewReader(hosted), "text/plain"))
	group, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "group", Type: "group", Format: "raw", AnonymousRead: true, MemberIDs: []string{proxy.ID, local.ID}})
	mustV10(t, err)
	read := func(repo, path string, status int, want []byte) {
		t.Helper()
		resp, err := http.Get(admin.BaseURL + "/repository/" + repo + "/" + path)
		mustV10(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		mustV10(t, err)
		if resp.StatusCode != status || want != nil && !bytes.Equal(want, body) {
			t.Fatalf("%s/%s: %d %q", repo, path, resp.StatusCode, body)
		}
	}
	checkIndex := func(source string, others int) {
		t.Helper()
		before := requests.Load()
		tree, err := admin.BrowseRepositoryTree(ctx, group.ID, &client.BrowseRepositoryTreeParams{MergeMembers: new(true)})
		mustV10(t, err)
		if requests.Load() != before || !tree.HasProxy || len(tree.GroupFiles) != 1 || tree.GroupFiles[0].Source != source || tree.GroupFiles[0].OtherSources != others {
			t.Fatalf("unexpected proxy listing: %+v", tree)
		}
	}
	checkIndex(local.Name, 0)
	read(proxy.Name, "warm", 200, payload)
	checkIndex(proxy.Name, 1)
	rule, err := admin.CreateRoutingRule(ctx, api.RoutingRuleInput{Name: "private", Mode: "block", Matchers: []string{"/cold", "/warm", `/query\?denied=1`}})
	mustV10(t, err)
	revoke.Store(new(func() {
		_, err := admin.UpdateRoutingRule(ctx, rule.ID, api.RoutingRuleInput{Name: rule.Name, Mode: rule.Mode, Matchers: append(slices.Clone(rule.Matchers), "/in-flight")})
		if err != nil {
			t.Error(err)
		}
	}))
	_, err = admin.UpdateRepository(ctx, proxy.ID, api.UpdateRepositoryRequest{RoutingRuleID: &rule.ID})
	mustV10(t, err)
	checkIndex(local.Name, 0)
	_, err = admin.UpdateRepository(ctx, proxy.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{OutboundProxyMode: new("inherit"), AllowedRedirectHosts: new([]string{"*", "*.example.org"}), MinimumReleaseAgeMinutes: new(30)}})
	mustV10(t, err)
	_, err = admin.UpdateRepository(ctx, proxy.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{RemoteIndexPath: new("index/root")}})
	mustV10(t, err)
	readBack, err := admin.GetRepository(ctx, proxy.ID)
	mustV10(t, err)
	if readBack.ProxyPolicy == nil || readBack.ProxyPolicy.MinimumReleaseAgeMinutes != 30 || readBack.ProxyPolicy.OutboundProxyMode != "inherit" || readBack.RoutingRuleID != rule.ID ||
		!slices.Equal(readBack.ProxyPolicy.AllowedRedirectHosts, []string{"*", "*.example.org"}) {
		t.Fatal(readBack)
	}
	secret := "proxy-fixture-" + f.namespace
	cfg := api.UpdateOutboundProxyRequest{OutboundProxyConfig: api.OutboundProxyConfig{URL: "socks5://proxy.example.org:1080", Username: "svc", BypassHosts: []string{"*.example.org"}}, Password: &secret}
	saved, err := admin.UpdateOutboundProxy(ctx, cfg)
	mustV10(t, err)
	if !saved.HasPassword || saved.RepositoryCount != 1 {
		t.Fatal(saved)
	}
	var ciphertext string
	mustV10(t, f.store.Pool().QueryRow(ctx, "SELECT value_json::text FROM system_settings WHERE key='outbound_proxy'").Scan(&ciphertext))
	if strings.Contains(ciphertext, secret) || !strings.Contains(ciphertext, "enc:") {
		t.Fatal("expected versioned encrypted outbound settings")
	}
	cfg.Password = nil
	saved, err = admin.UpdateOutboundProxy(ctx, cfg)
	mustV10(t, err)
	if !saved.HasPassword {
		t.Fatal("lost unchanged credential")
	}
	var referenced *client.APIError
	if err := admin.DeleteRoutingRule(ctx, rule.ID); !errors.As(err, &referenced) || referenced.Status != 409 || !slices.Equal(referenced.References, []string{proxy.Name}) {
		t.Fatalf("bound rule: %v", err)
	}
	trial, err := admin.TestRoutingRule(ctx, api.RoutingRuleTestRequest{Draft: &api.RoutingRuleDraft{Mode: "block", Matchers: rule.Matchers}, Path: "query?denied=1"})
	mustV10(t, err)
	if trial.Allowed || !trial.Matched || trial.Path != "/query?denied=1" {
		t.Fatal(trial)
	}
	before := requests.Load()
	read(proxy.Name, "cold", 403, nil)
	read(proxy.Name, "warm", 403, nil)
	read(proxy.Name, "query?denied=1", 403, nil)
	read(group.Name, "warm", 200, hosted)
	if requests.Load() != before {
		t.Fatal("blocked reads contacted upstream")
	}

	_, err = admin.UpdateRepository(ctx, proxy.ID, api.UpdateRepositoryRequest{ProxyPolicy: &api.ProxyPolicyPatch{OutboundProxyMode: new("direct")}})
	mustV10(t, err)
	read(proxy.Name, "in-flight", 403, nil)
	proxyID, err := domain.ParseRepoID(proxy.ID)
	mustV10(t, err)
	if _, err := f.store.GetAssetByPath(ctx, proxyID, "in-flight"); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("blocked in-flight asset was published: %v", err)
	}
}

func TestLiveAnonymousReadPatchPreservesGroupMembers(t *testing.T) {
	f := newV10Fixture(t, "arka-v10-test")
	admin := f.server(t)
	ctx := f.ctx
	private := func(name string) api.Repository {
		repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{
			Name: name, Format: "raw", Type: "hosted", AnonymousRead: false,
		})
		mustV10(t, err)
		return repo
	}
	a, b, untouched := private("selected-a"), private("selected-b"), private("untouched")
	group, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{
		Name: "selected-group", Format: "raw", Type: "group", AnonymousRead: false, MemberIDs: []string{a.ID, b.ID},
	})
	mustV10(t, err)
	payload := []byte("access fixture " + f.namespace)
	f.cleanupBlobs(t, payload)
	for _, repo := range []api.Repository{a, b, untouched} {
		mustV10(t, admin.UploadAsset(ctx, repo.Name, "test.bin", bytes.NewReader(payload), "application/octet-stream"))
	}
	guest := client.New(admin.BaseURL, "")
	_, err = guest.UpdateRepository(ctx, a.ID, api.UpdateRepositoryRequest{AnonymousRead: new(true)})
	if err == nil {
		t.Fatal("anonymous patch unexpectedly succeeded")
	}
	if err := guest.DownloadAsset(ctx, a.Name, "test.bin", io.Discard); err == nil {
		t.Fatal("private asset was anonymously readable")
	}
	for _, repo := range []api.Repository{a, b, group} {
		result, err := admin.UpdateRepository(ctx, repo.ID, api.UpdateRepositoryRequest{AnonymousRead: new(true)})
		mustV10(t, err)
		if !result.AnonymousRead {
			t.Fatalf("did not enable anonymous read for %s", repo.Name)
		}
		if repo.ID == group.ID && !slices.Equal(result.MemberIDs, []string{a.ID, b.ID}) {
			t.Fatalf("group order changed: %v", result.MemberIDs)
		}
		mustV10(t, guest.DownloadAsset(ctx, repo.Name, "test.bin", io.Discard))
	}
	if err := guest.DownloadAsset(ctx, untouched.Name, "test.bin", io.Discard); err == nil {
		t.Fatal("unselected private asset became anonymously readable")
	}
	_, err = admin.UpdateRepository(ctx, a.ID, api.UpdateRepositoryRequest{AnonymousRead: new(false)})
	mustV10(t, err)
	if err := guest.DownloadAsset(ctx, a.Name, "test.bin", io.Discard); err == nil {
		t.Fatal("asset remained anonymously readable after access was disabled")
	}
}
