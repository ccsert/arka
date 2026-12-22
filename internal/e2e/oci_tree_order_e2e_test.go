package e2e

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLivePostgresOCITreeVersionOrder(t *testing.T) {
	f := newV10Fixture(t, "arka-r13-tree", oci.New())
	admin := f.server(t)
	ctx := f.ctx
	repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "tree-images", Format: "oci", Type: "hosted"})
	mustV10(t, err)
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	const prefix = "manifests/tags/team/app/"
	// Seed the catalog directly in this isolated schema: the management tree
	// only reads asset metadata. The browser fixture publishes via OCI.
	for _, suffix := range []string{"latest", "v2.10.0", "2.9.0", "0.1.0", "0.1.0-1", "old-branch", "new-branch", "hidden/nested/file", "visible/deeper/file"} {
		seedOCITreeAsset(t, f, id, prefix+suffix)
	}
	for i := 2; i <= 205; i++ {
		seedOCITreeAsset(t, f, id, prefix+fmt.Sprintf("0.1.0-%d", i))
	}
	_, err = f.store.Pool().Exec(ctx, `UPDATE assets SET updated_at=CASE path WHEN $2 THEN '2026-12-20'::timestamptz ELSE '2026-12-21'::timestamptz END WHERE repo_id=$1 AND path IN ($2,$3)`, id, prefix+"old-branch", prefix+"new-branch")
	mustV10(t, err)
	expected := []string{"latest", "v2.10.0", "2.9.0", "0.1.0"}
	for i := 205; i > 0; i-- {
		expected = append(expected, fmt.Sprintf("0.1.0-%d", i))
	}
	expected = append(expected, "new-branch", "old-branch")
	browse := func(c *client.Client, p string, limit int, cursor string) api.AssetTreeResponse {
		t.Helper()
		got, err := c.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{Prefix: &p, Limit: &limit, Cursor: &cursor})
		mustV10(t, err)
		return got
	}
	var got []string
	cursor := ""
	for n := 0; n < 4; n++ {
		page := browse(admin, prefix, 100, cursor)
		if page.TotalEntries != int64(len(expected)+2) {
			t.Fatalf("count: %d", page.TotalEntries)
		}
		if n == 0 && (len(page.Directories) != 2 || page.Directories[1].CompactPrefix != prefix+"visible/deeper/") {
			t.Fatalf("directories: %+v", page.Directories)
		}
		for _, a := range page.Files {
			got = append(got, strings.TrimPrefix(a.Path, prefix))
		}
		if !page.HasMore {
			break
		}
		if page.NextCursor == "" || cursor == page.NextCursor {
			t.Fatal("cursor did not advance")
		}
		cursor = page.NextCursor
	}
	if !slices.Equal(got, expected) {
		t.Fatalf("globally paged tags: got %v, expected %v", got, expected)
	}
	user, err := admin.CreateUser(ctx, api.CreateUserRequest{Username: "tree-versions", Password: "tree-versions-fixture-password", Role: "member"})
	mustV10(t, err)
	for _, name := range []string{"0.1.0-99", "0.1.0-100", "visible"} {
		_, err := admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "read", PathPrefix: prefix + name})
		mustV10(t, err)
	}
	login, err := admin.Login(ctx, api.LoginRequest{Username: user.Username, Password: "tree-versions-fixture-password"})
	mustV10(t, err)
	member := client.New(admin.BaseURL, login.Token)
	first := browse(member, prefix, 2, "")
	if first.TotalEntries != 3 || len(first.Directories) != 1 || first.Directories[0].Name != "visible" || len(first.Files) != 1 || first.Files[0].Path != prefix+"0.1.0-100" {
		t.Fatalf("scoped first page: %+v", first)
	}
	second := browse(member, prefix, 2, first.NextCursor)
	if second.TotalEntries != 3 || second.HasMore || len(second.Files) != 1 || second.Files[0].Path != prefix+"0.1.0-99" {
		t.Fatalf("scoped continuation: %+v", second)
	}
	_, err = admin.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{Prefix: new(prefix), Cursor: new("f:@v1.invalid")})
	expectArkaStatus(t, err, http.StatusBadRequest)
}

func seedOCITreeAsset(t *testing.T, f v10Fixture, id domain.RepoID, path string) {
	t.Helper()
	payload := []byte("r13 isolated tree order " + f.namespace)
	// Seed one reusable blob through the fixture service rather than requiring
	// the protocol to create related digest rows.
	blob, err := f.store.UpsertBlob(f.ctx, domain.Blob{PoolID: f.pool.ID, SHA256: sha256Hex(payload), SizeBytes: int64(len(payload))})
	mustV10(t, err)
	_, err = f.store.UpsertAsset(f.ctx, domain.Asset{RepoID: id, BlobID: blob.ID, Path: path, SHA256: blob.SHA256, SizeBytes: int64(len(payload))})
	mustV10(t, err)
}
