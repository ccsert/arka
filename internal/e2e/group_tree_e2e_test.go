package e2e

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveMergedGroupTree(t *testing.T) {
	f := newOperationsFixture(t)
	ctx := f.ctx
	create := func(name, format string, ids ...string) api.Repository {
		t.Helper()
		kind := "hosted"
		if len(ids) > 0 {
			kind = "group"
		}
		repo, err := f.auth.CreateRepository(ctx, api.CreateRepositoryRequest{Name: name, Type: kind, Format: format, MemberIDs: ids})
		mustOperations(t, err)
		return repo
	}
	a := create("tree-a", "raw")
	b := create("tree-b", "raw")
	left := create("tree-left", "raw", a.ID)
	right := create("tree-right", "raw", a.ID)
	root := create("tree-root", "raw", left.ID, b.ID, right.ID)
	username, password := "group-reader", "group-reader-test-password"
	user, err := f.auth.CreateUser(ctx, api.CreateUserRequest{Username: username, Password: password, Role: "member"})
	mustOperations(t, err)
	grant := func(repo api.Repository, prefix string) {
		t.Helper()
		_, err := f.auth.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "read", PathPrefix: prefix})
		mustOperations(t, err)
	}
	grant(root, "docs/")
	grant(left, "docs/one/")
	grant(right, "docs/two/")
	grant(a, "")
	grant(b, "docs/two/")
	login, err := f.auth.Login(ctx, api.LoginRequest{Username: username, Password: password})
	mustOperations(t, err)
	reader := client.New(f.auth.BaseURL, login.Token)
	upload := func(r api.Repository, p, v string) {
		t.Helper()
		mustOperations(t, f.auth.UploadAsset(ctx, r.Name, p, strings.NewReader(v), "text/plain"))
	}
	for _, p := range []string{"docs/one/same", "docs/two/same", "docs/two/only-a", "docs/secret/hidden", "other/private"} {
		upload(a, p, "alpha")
	}
	for _, p := range []string{"docs/one/same", "docs/two/same", "docs/two/only-b", "docs/two", "other/secret"} {
		upload(b, p, "beta")
	}
	page := func(c *client.Client, repo api.Repository, prefix, cursor string, limit int) api.AssetTreeResponse {
		t.Helper()
		tree, err := c.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{MergeMembers: new(true), IncludeMembers: new(true), Prefix: &prefix, Limit: &limit, Cursor: &cursor})
		mustOperations(t, err)
		if !tree.Merged || len(tree.Files) > 0 {
			t.Fatal(tree)
		}
		return tree
	}
	top := page(reader, root, "", "", 1)
	if top.TotalEntries != 1 || len(top.Directories) != 1 || top.Directories[0].ItemCount != 4 || top.HasMore || len(top.Members) != 2 {
		t.Fatal(top)
	}
	first := page(reader, root, "docs", "", 1)
	if first.TotalEntries != 2 || first.NextCursor != "d:one" || !first.HasMore || first.Directories[0].ItemCount != 1 {
		t.Fatal(first)
	}
	next := page(reader, root, "docs/", first.NextCursor, 1)
	if next.HasMore || next.TotalEntries != 2 || next.Directories[0].ItemCount != 3 {
		t.Fatal(next)
	}
	one := page(reader, root, "docs/one/", "", 1)
	if len(one.GroupFiles) != 1 || one.GroupFiles[0].OtherSources != 0 || one.GroupFiles[0].Source != a.Name {
		t.Fatal(one)
	}
	// A reaches the second directory only through the last route, behind B.
	check := func(want string, body string) {
		t.Helper()
		cursor := ""
		for i, p := range []string{"only-a", "only-b", "same"} {
			got := page(reader, root, "docs/two/", cursor, 1)
			if got.TotalEntries != 3 || len(got.GroupFiles) != 1 || got.GroupFiles[0].Path != "docs/two/"+p || got.HasMore != (i < 2) {
				t.Fatal(got)
			}
			cursor = got.NextCursor
			if i == 2 {
				row := got.GroupFiles[0]
				if row.Source != want || row.OtherSources != 1 || row.SizeBytes != int64(len(body)) || row.DownloadPath != "/repository/tree-root/docs/two/same" {
					t.Fatal(row)
				}
				var downloaded bytes.Buffer
				mustOperations(t, reader.DownloadAsset(ctx, root.Name, row.Path, &downloaded))
				if downloaded.String() != body {
					t.Fatal(downloaded.String())
				}
			}
		}
	}
	check(b.Name, "beta")
	_, err = f.auth.UpdateRepository(ctx, root.ID, api.UpdateRepositoryRequest{MemberIDs: []string{right.ID, b.ID, left.ID}})
	mustOperations(t, err)
	check(a.Name, "alpha")
	// A directory and a file can share a basename. Both are kept for the admin.
	docs := page(f.auth, root, "docs/", "", 5)
	if docs.TotalEntries != 4 || len(docs.Directories) != 3 || len(docs.GroupFiles) != 1 || docs.GroupFiles[0].Path != "docs/two" {
		t.Fatal(docs)
	}
	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--url", reader.BaseURL, "--token", reader.Token, "asset", "tree", root.ID, "--merge-members", "--prefix", "docs/two/", "--json"})
	mustOperations(t, cmd.ExecuteContext(ctx))
	var result api.AssetTreeResponse
	mustOperations(t, json.Unmarshal(out.Bytes(), &result))
	if len(result.GroupFiles) != 3 || len(result.Members) != 0 || result.GroupFiles[2].Source != a.Name {
		t.Fatal(result)
	}
	_, err = reader.BrowseRepositoryTree(ctx, root.ID, &client.BrowseRepositoryTreeParams{MergeMembers: new(true), Order: new("version")})
	expectArkaStatus(t, err, 400)
	m := create("group-tree-java", "maven")
	group := create("group-tree-library", "maven", m.ID)
	upload(m, "org/demo/library/1.0/library-1.0.jar", "package")
	java := page(f.auth, group, "org/demo/library/1.0/", "", 10)
	if len(java.GroupFiles) != 1 || java.GroupFiles[0].DownloadPath != "/repository/group-tree-library/org/demo/library/1.0/library-1.0.jar" {
		t.Fatal(java)
	}
	var jar bytes.Buffer
	mustOperations(t, f.auth.DownloadAsset(ctx, group.Name, java.GroupFiles[0].Path, &jar))
	if jar.String() != "package" {
		t.Fatal(jar.String())
	}
}
