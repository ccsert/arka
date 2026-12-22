package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/events"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/httpapi"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/internal/store/postgres"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
	"github.com/jackc/pgx/v5"
)

func TestLiveRepositoryDirectoryAndScopedSearch(t *testing.T) {
	dsn := ""
	for _, key := range []string{"ARKA_TEST_USAGE_DATABASE_URL", "ARKA_TEST_DATABASE_URL", "ARKA_E2E_DATABASE_URL"} {
		if dsn = os.Getenv(key); dsn != "" {
			break
		}
	}
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pgx.Connect(ctx, dsn)
	must(err)
	defer conn.Close(context.Background())
	schema := "search_" + strings.ReplaceAll(domain.NewRepoID().String(), "-", "")
	_, err = conn.Exec(ctx, "CREATE SCHEMA "+schema)
	must(err)
	defer func() {
		_, err := conn.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		must(err)
	}()
	uri, err := url.Parse(dsn)
	must(err)
	params := uri.Query()
	params.Set("search_path", schema)
	uri.RawQuery = params.Encode()
	pg, err := postgres.Open(ctx, uri.String())
	must(err)
	defer pg.Close()
	must(pg.Migrate(ctx))

	pool, err := pg.CreatePool(ctx, domain.StoragePool{Name: "directory", Driver: "fs"})
	must(err)
	repository := func(name, format string, public bool) domain.Repository {
		t.Helper()
		repo, err := pg.CreateRepository(ctx, domain.Repository{
			Name: name, Format: format, Description: "Directory QA", PoolID: pool.ID,
			Type: domain.RepoTypeHosted, Online: true, AnonymousRead: public, QuotaBytes: 10000,
		})
		must(err)
		return repo
	}
	whole := repository("a-whole", "raw", false)
	pathOnly := repository("b-path", "fixture", false)
	complex := repository("c-selector", "raw", false)
	literal := repository("d-literal", "raw", false)
	coordinate := repository("e-coordinate", "raw", false)
	denied := repository("f-denied", "raw", false)
	public := repository("g-public", "raw", true)

	blob, err := pg.UpsertBlob(ctx, domain.Blob{PoolID: pool.ID, SHA256: "qa", SizeBytes: 10})
	must(err)
	hiddenBlob, err := pg.UpsertBlob(ctx, domain.Blob{PoolID: pool.ID, SHA256: "restricted", SizeBytes: 31})
	must(err)
	asset := func(repo domain.Repository, path string) {
		t.Helper()
		stored := blob
		if repo.ID == denied.ID || path == "visible-almost/hidden" {
			stored = hiddenBlob
		}
		_, err := pg.UpsertAsset(ctx, domain.Asset{RepoID: repo.ID, BlobID: stored.ID, Path: path, SizeBytes: stored.SizeBytes})
		must(err)
	}
	asset(whole, "whole")
	asset(pathOnly, "allowed/_visible")
	asset(pathOnly, "/allowed/leading")
	asset(pathOnly, "allowed-other/blocked")
	asset(pathOnly, "dot/visible")
	asset(pathOnly, "allowed/%2E%2E/invalid")
	asset(literal, "visible/%_literal")
	asset(literal, "visible-almost/hidden")
	asset(coordinate, "different-folder/match-coordinate")
	asset(denied, "secret")
	asset(public, "public")
	for i := range 140 {
		asset(complex, fmt.Sprintf("before/%03d", i))
	}
	asset(complex, "visible/final")

	formats := spi.NewFormatRegistry()
	formats.MustRegister(raw.New())
	authorization := auth.NewService(pg, "directory-search-test-signing-key", time.Hour)
	k := core.NewKernel(core.KernelOptions{Store: pg, Auth: authorization, Formats: formats, Events: events.NewBus()})
	defer k.Shutdown(context.Background())
	server := httptest.NewServer(httpapi.NewServer(httpapi.ServerOptions{Kernel: k}).Handler())
	defer server.Close()
	account := func(username string, role domain.Role) (domain.User, *client.Client) {
		t.Helper()
		user, err := pg.CreateUser(ctx, domain.User{Username: username, Role: role})
		must(err)
		token, _, err := authorization.IssueSessionToken(user)
		must(err)
		return user, client.New(server.URL, token)
	}
	_, admin := account("admin", domain.RoleAdmin)
	member, cli := account("member", domain.RoleMember)
	_, outsider := account("outsider", domain.RoleMember)
	grant := func(repo domain.Repository, prefix string, selector *domain.SelectorID) {
		t.Helper()
		_, err := pg.UpsertGrant(ctx, domain.Grant{RepoID: repo.ID, UserID: &member.ID, Permission: domain.PermRead, PathPrefix: prefix, SelectorID: selector})
		must(err)
	}
	selector := func(name, expression string) *domain.SelectorID {
		t.Helper()
		s, err := pg.SaveContentSelector(ctx, domain.ContentSelector{Name: name, Expression: expression}, nil)
		must(err)
		return &s.ID
	}
	grant(whole, "", nil)
	grant(pathOnly, "allowed", nil)
	grant(pathOnly, "dot.", nil)
	grant(complex, "", selector("complex", `path =~ "/visible/.*"`))
	grant(literal, "", selector("literal", `path =^ "/visible/%_"`))
	grant(coordinate, "match-coordinate", nil)

	directory := func(who *client.Client, query *client.ListRepositoriesParams, total int, names ...string) api.RepositoryList {
		t.Helper()
		page, err := who.ListRepositories(ctx, query)
		must(err)
		got := make([]string, 0, len(page.Items))
		for _, item := range page.Items {
			got = append(got, item.Name)
		}
		if page.Total != total || !slices.Equal(got, names) {
			t.Fatalf("directory total=%d names=%v, want %d %v", page.Total, got, total, names)
		}
		return page
	}
	directory(admin, nil, 7, whole.Name, pathOnly.Name, complex.Name, literal.Name, coordinate.Name, denied.Name, public.Name)
	directory(admin, &client.ListRepositoriesParams{Offset: new(0)}, 7, whole.Name, pathOnly.Name, complex.Name, literal.Name, coordinate.Name, denied.Name, public.Name)
	directory(admin, &client.ListRepositoriesParams{Limit: new(1), Offset: new(20)}, 7)
	directory(outsider, &client.ListRepositoriesParams{Limit: new(1)}, 1, public.Name)
	if page := directory(cli, &client.ListRepositoriesParams{Limit: new(1)}, 6, whole.Name); page.Items[0].AssetCount != 1 {
		t.Fatal(page)
	}
	for offset, repo := range []domain.Repository{pathOnly, complex, literal, coordinate} {
		page := directory(cli, &client.ListRepositoriesParams{Limit: new(1), Offset: new(offset + 1)}, 6, repo.Name)
		detail, err := cli.GetRepository(ctx, repo.ID.String())
		must(err)
		if !detail.UsageRestricted || detail.TotalBytes != 0 || detail.AssetCount != 0 {
			t.Fatalf("detail must withhold global usage: %+v", detail)
		}
		if !page.Items[0].UsageRestricted || page.Items[0].AssetCount != 0 || page.Items[0].TotalBytes != 0 {
			t.Fatalf("scoped stats exposed: %+v", page.Items[0])
		}
	}
	t.Run("overview counts only authorized paths and deduplicates shared blobs", func(t *testing.T) {
		for _, test := range []struct {
			who  *client.Client
			want api.OverviewStats
		}{
			{admin, api.OverviewStats{Repositories: 7, Assets: 152, UniqueBlobs: 2, TotalBytes: 41}},
			{cli, api.OverviewStats{Scoped: true, Repositories: 6, Assets: 8, UniqueBlobs: 1, TotalBytes: 10}},
			{outsider, api.OverviewStats{Scoped: true, Repositories: 1, Assets: 1, UniqueBlobs: 1, TotalBytes: 10}},
		} {
			got, err := test.who.GetOverview(ctx)
			if err != nil || got != test.want {
				t.Fatalf("overview got %+v, want %+v: %v", got, test.want, err)
			}
		}
		_, err := client.New(server.URL, "").GetOverview(ctx)
		var problem *client.APIError
		if !errors.As(err, &problem) || problem.Status != http.StatusUnauthorized {
			t.Fatalf("anonymous overview: %v", err)
		}
	})
	sortBy := &client.ListRepositoriesParams{Limit: new(1), Sort: new("assets"), Direction: new("desc")}
	directory(admin, sortBy, 7, complex.Name)
	directory(cli, sortBy, 6, whole.Name)
	directory(cli, &client.ListRepositoriesParams{Q: new("DIRECTORY QA"), Format: new("raw"), Type: new("hosted"), Access: new("public")}, 1, public.Name)

	exact := func(who *client.Client, repo domain.Repository, offset int, total int64, paths ...string) {
		t.Helper()
		out, err := who.SearchAssets(ctx, &client.SearchAssetsParams{Repo: &repo.Name, Offset: &offset, Limit: new(1)})
		must(err)
		if out.Total != total || out.TotalExact != nil || out.NextCursor != "" || !slices.Equal(searchResultPaths(out), paths) {
			t.Fatalf("exact %s: %+v, want %d %v", repo.Name, out, total, paths)
		}
	}
	exact(admin, complex, 140, 141, "visible/final")
	exact(cli, whole, 0, 1, "whole")
	exact(cli, pathOnly, 1, 3, "allowed/_visible")
	exact(cli, pathOnly, 2, 3, "dot/visible")
	exact(cli, literal, 0, 1, "visible/%_literal")
	exact(cli, coordinate, 0, 1, "different-folder/match-coordinate")
	exact(cli, denied, 0, 0)
	exact(outsider, pathOnly, 0, 0)

	bounded := &client.SearchAssetsParams{Repo: &complex.Name, CountMode: new("bounded"), Limit: new(1)}
	first, err := cli.SearchAssets(ctx, bounded)
	must(err)
	if first.TotalExact == nil || *first.TotalExact || first.Total != 0 || len(first.Items) != 0 || first.NextCursor == "" {
		t.Fatalf("first bounded page should exhaust its budget without a hit: %+v", first)
	}
	bounded.Cursor = &first.NextCursor
	second, err := cli.SearchAssets(ctx, bounded)
	must(err)
	if second.TotalExact == nil || *second.TotalExact || second.Total != 1 || !slices.Equal(searchResultPaths(second), []string{"visible/final"}) || second.NextCursor != "" {
		t.Fatalf("bounded continuation: %+v", second)
	}
	assertInvalid := func(who *client.Client, query *client.SearchAssetsParams) {
		t.Helper()
		_, err := who.SearchAssets(ctx, query)
		var problem *client.APIError
		if !errors.As(err, &problem) || problem.Status != http.StatusBadRequest {
			t.Fatalf("wanted invalid cursor/offset for %+v, got %v", query, err)
		}
	}
	assertInvalid(outsider, bounded)
	changed := *bounded
	changed.Q = new("different query")
	assertInvalid(cli, &changed)
	changed = *bounded
	changed.Offset = new(1)
	assertInvalid(cli, &changed)
	for _, cursor := range []string{"malformed", strings.Repeat("x", 8193), tamperSearchCursor(first.NextCursor),
		noncanonicalSearchCursor(first.NextCursor),
		first.NextCursor[:30] + "\n" + first.NextCursor[30:],
		first.NextCursor[:30] + "\r" + first.NextCursor[30:],
	} {
		changed := *bounded
		changed.Cursor = &cursor
		assertInvalid(cli, &changed)
	}

	empty := repository("empty-selector", "raw", false)
	private := repository("private-selector", "raw", false)
	visibleSelector := selector("visible", `path =^ "/visible/"`)
	for _, repo := range []domain.Repository{empty, private} {
		grant(repo, "", visibleSelector)
	}
	for i := range 129 {
		asset(private, fmt.Sprintf("private/%03d", i))
	}
	searchBounded := func(repo domain.Repository) api.SearchAssetList {
		t.Helper()
		out, err := cli.SearchAssets(ctx, &client.SearchAssetsParams{Repo: &repo.Name, CountMode: new("bounded"), Limit: new(1)})
		must(err)
		return out
	}
	emptyPage, privatePage := searchBounded(empty), searchBounded(private)
	if !reflect.DeepEqual(emptyPage, privatePage) || len(privatePage.Items) != 0 || privatePage.NextCursor != "" || privatePage.Total != 0 {
		t.Fatalf("bounded search distinguishes empty and hidden repositories: empty=%+v hidden=%+v", emptyPage, privatePage)
	}

	intersection := repository("intersection", "fixture", false)
	grant(intersection, "visible/allowed/", visibleSelector)
	asset(intersection, "Visible/allowed/selector-is-case-sensitive")
	asset(intersection, "visible/Allowed/prefix-is-case-sensitive")
	asset(intersection, "visible/allowed/final")
	for i := range 129 {
		asset(intersection, fmt.Sprintf("visible/aaa/%03d", i))
	}
	merged := searchBounded(intersection)
	if !slices.Equal(searchResultPaths(merged), []string{"visible/allowed/final"}) || merged.Total != 1 || merged.NextCursor != "" {
		t.Fatalf("selector and prefix should intersect before limiting: %+v", merged)
	}
	exact(cli, intersection, 0, 1, "visible/allowed/final")

	rawEmpty := repository("raw-empty-intersection", "raw", false)
	rawPrivate := repository("raw-private-intersection", "raw", false)
	for _, repo := range []domain.Repository{rawEmpty, rawPrivate} {
		grant(repo, "visible/allowed/", visibleSelector)
	}
	for i := range 129 {
		asset(rawPrivate, fmt.Sprintf("visible/private/%03d", i))
	}
	rawEmptyPage, rawPrivatePage := searchBounded(rawEmpty), searchBounded(rawPrivate)
	if !reflect.DeepEqual(rawEmptyPage, rawPrivatePage) || len(rawPrivatePage.Items) != 0 || rawPrivatePage.NextCursor != "" {
		t.Fatalf("bounded raw intersection distinguishes empty and hidden repositories: empty=%+v hidden=%+v", rawEmptyPage, rawPrivatePage)
	}
	asset(rawPrivate, "//visible/allowed/file")
	rawVisible := searchBounded(rawPrivate)
	if !slices.Equal(searchResultPaths(rawVisible), []string{"//visible/allowed/file"}) || rawVisible.NextCursor != "" {
		t.Fatalf("bounded raw intersection lost a legacy leading-slash path: %+v", rawVisible)
	}
	exact(cli, rawPrivate, 0, 1, "//visible/allowed/file")

	multi := []domain.Repository{repository("multi-first", "fixture-multi", false), repository("multi-second", "fixture-multi", false)}
	slices.SortFunc(multi, func(a, b domain.Repository) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	var wantRepos, wantPaths []string
	for _, repo := range multi {
		grant(repo, "", nil)
		for _, path := range []string{"a", strings.Repeat("b", 5000)} {
			asset(repo, path)
			wantRepos, wantPaths = append(wantRepos, repo.ID.String()), append(wantPaths, path)
		}
	}
	multiQuery := &client.SearchAssetsParams{Format: new("fixture-multi"), CountMode: new("bounded"), Limit: new(1)}
	var cursorLength int
	for i, repo := range wantRepos {
		page, err := cli.SearchAssets(ctx, multiQuery)
		must(err)
		if len(page.Items) != 1 || page.Items[0].RepoID != repo || page.Items[0].Path != wantPaths[i] {
			t.Fatalf("unexpected hit on page %d: %+v", i, page)
		}
		if i == len(wantRepos)-1 {
			if page.NextCursor != "" {
				t.Fatal("unexpected cursor on last page")
			}
			break
		}
		if i == 0 {
			cursorLength = len(page.NextCursor)
		}
		if page.NextCursor == "" || len(page.NextCursor) != cursorLength {
			t.Fatalf("cursor length depends on position: %d vs %d", len(page.NextCursor), cursorLength)
		}
		multiQuery.Cursor = &page.NextCursor
	}

	names := make([]string, 51)
	for i := range names {
		names[i] = repository(fmt.Sprintf("offset-fixture-%02d", i), "raw", false).Name
	}
	unpaged := &client.ListRepositoriesParams{Q: new("offset-fixture"), SkipStats: new(true)}
	directory(admin, unpaged, len(names), names...)
	firstPage := *unpaged
	firstPage.Offset = new(0)
	directory(admin, &firstPage, len(names), names[:50]...)

	group, err := pg.CreateRepository(ctx, domain.Repository{
		Name: "directory-group", Format: "raw", Type: domain.RepoTypeGroup, Online: true, PoolID: pool.ID,
		MemberIDs: []domain.RepoID{denied.ID, public.ID, whole.ID},
	})
	must(err)
	grant(group, "", nil)
	groupOnly := &client.ListRepositoriesParams{Type: new("group"), Limit: new(1)}
	checkMembers := func(who *client.Client, want ...string) {
		t.Helper()
		page := directory(who, groupOnly, 1, group.Name)
		detail, err := who.GetRepository(ctx, group.ID.String())
		must(err)
		if !slices.Equal(detail.MemberIDs, want) {
			t.Fatalf("group detail members=%v, want %v", detail.MemberIDs, want)
		}
		if !slices.Equal(page.Items[0].MemberIDs, want) {
			t.Fatalf("group members=%v, want %v", page.Items[0].MemberIDs, want)
		}
	}
	checkMembers(cli, public.ID.String(), whole.ID.String())
	checkMembers(admin, denied.ID.String(), public.ID.String(), whole.ID.String())
	_, err = pg.UpsertGrant(ctx, domain.Grant{RepoID: group.ID, UserID: &member.ID, Permission: domain.PermAdmin})
	must(err)
	checkMembers(cli, denied.ID.String(), public.ID.String(), whole.ID.String())

	// An off-page repository with unusable credentials must never be decoded.
	offPage := repository("zz-corrupt-credentials", "raw", false)
	_, err = pg.Pool().Exec(ctx, "UPDATE repositories SET upstream_config=$1::jsonb WHERE id=$2", `"enc:v1:unknown:invalid"`, offPage.ID)
	must(err)
	directory(admin, &client.ListRepositoriesParams{Limit: new(1)}, 67, whole.Name)
	directory(admin, &client.ListRepositoriesParams{Q: new("directory-group")}, 1, group.Name)

}

func searchResultPaths(page api.SearchAssetList) []string {
	out := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		out = append(out, item.Path)
	}
	return out
}

func tamperSearchCursor(cursor string) string {
	i := strings.LastIndexByte(cursor, ':') + 1
	replacement := "A"
	if cursor[i] == 'A' {
		replacement = "B"
	}
	return cursor[:i] + replacement + cursor[i+1:]
}

// A fixed search envelope ends with an incomplete Base64 quantum. Setting an
// unused bit changes its spelling while leaving the decoded ciphertext intact.
func noncanonicalSearchCursor(cursor string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	last := len(cursor) - 1
	return cursor[:last] + string(alphabet[strings.IndexByte(alphabet, cursor[last])|1])
}
