package postgres

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestCatalogSearchPageSemantics(t *testing.T) {
	s, repo, base := searchUsageFixture(t)
	ctx := t.Context()
	art, err := s.UpsertArtifact(ctx, domain.Artifact{RepoID: repo.ID, Namespace: "edge", Name: "match", Version: "1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"a-match", "b%_literal", "c-other"} {
		a := base
		a.Path = path
		a.SHA256 = "digest"
		if path != "c-other" {
			a.ArtifactID = &art.ID
		}
		if _, err = s.UpsertAsset(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	admin := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
	check := func(actor domain.Principal, filters spi.AssetSearchFilters, offset int, total int64, path string, scoped bool) {
		t.Helper()
		page, err := s.SearchCatalogPage(ctx, actor, "", repo.Name, filters, 1, offset)
		if err != nil || page.Total != total || page.RequiresPathAuth != scoped {
			t.Fatal(filters, page, err)
		}
		if path == "" {
			if len(page.Items) != 0 {
				t.Fatal(page.Items)
			}
			return
		}
		if len(page.Items) != 1 || page.Items[0].Asset.Path != path || page.Items[0].Repository.ID != repo.ID || page.Items[0].Repository.Name != repo.Name {
			t.Fatal(page)
		}
	}
	check(admin, spi.AssetSearchFilters{Query: "MATCH"}, 1, 2, "b%_literal", false)
	check(admin, spi.AssetSearchFilters{Query: "%_"}, 0, 1, "b%_literal", false)
	check(admin, spi.AssetSearchFilters{Query: "e\x1fm"}, 0, 0, "", false)
	check(admin, spi.AssetSearchFilters{SHA256: "digest"}, 9, 3, "", false)
	check(admin, spi.AssetSearchFilters{Query: repo.Name}, 0, 3, "a-match", false)
	check(admin, spi.AssetSearchFilters{Query: "match", Version: "2"}, 0, 0, "", false)
	check(domain.Principal{Role: domain.RoleAdmin}, spi.AssetSearchFilters{}, 0, 0, "", false)
	user, err := s.CreateUser(ctx, domain.User{ID: domain.NewUserID(), Username: repo.Name, Role: domain.RoleMember})
	if err != nil {
		t.Fatal(err)
	}
	defer s.pool.Exec(ctx, "DELETE FROM users WHERE id=$1", user.ID)
	actor := domain.Principal{Authenticated: true, Role: domain.RoleMember, UserID: user.ID}
	check(actor, spi.AssetSearchFilters{}, 0, 0, "", false)
	if _, err = s.UpsertGrant(ctx, domain.Grant{UserID: &user.ID, RepoID: repo.ID, Permission: domain.PermRead, PathPrefix: "a-*"}); err != nil {
		t.Fatal(err)
	}
	check(actor, spi.AssetSearchFilters{SHA256: "digest"}, 0, 0, "", true)
	team, err := s.CreateTeam(ctx, domain.Team{Name: repo.Name})
	if err != nil {
		t.Fatal(err)
	}
	defer s.DeleteTeam(ctx, team.ID)
	if _, err = s.UpsertGrant(ctx, domain.Grant{TeamID: &team.ID, RepoID: repo.ID, Permission: domain.PermWrite}); err != nil {
		t.Fatal(err)
	}
	check(actor, spi.AssetSearchFilters{SHA256: "digest"}, 0, 0, "", true)
	if err = s.AddTeamMember(ctx, team.ID, user.ID, "manual"); err != nil {
		t.Fatal(err)
	}
	check(actor, spi.AssetSearchFilters{SHA256: "digest"}, 2, 3, "c-other", false)
	repo.Online = false
	if _, err = s.UpdateRepository(ctx, repo); err != nil {
		t.Fatal(err)
	}
	check(admin, spi.AssetSearchFilters{SHA256: "digest"}, 0, 0, "", false)
}

func TestScopedSearchNarrowsCandidatesBeforeAuthorization(t *testing.T) {
	s, repo, base := searchUsageFixture(t)
	ctx := t.Context()
	for _, path := range []string{"exact", "folder/a", "folder/b", "folder-other/a", "excluded"} {
		base.Path = path
		if _, err := s.UpsertAsset(ctx, base); err != nil {
			t.Fatal(err)
		}
	}
	for _, filters := range []spi.AssetSearchFilters{{}, {Query: repo.Name}} {
		var checked []string
		page, err := s.SearchScopedAssetsPage(ctx, spi.ScopedAssetSearch{
			Scopes: []spi.AssetSearchScope{{Repository: repo.ID, Paths: []spi.AssetSearchGrantPath{
				{Prefixes: []spi.AssetSearchPathRule{{Value: "exact", Exact: true}}}, {Selector: &spi.AssetSearchPathRule{Value: "/folder/", Canonical: true}},
			}}},
			Limit: 1, Offset: 1, Filters: filters,
			Allow: func(_ domain.RepoID, path string) bool {
				checked = append(checked, path)
				return path != "folder/a"
			},
		})
		if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Asset.Path != "folder/b" {
			t.Fatalf("page=%+v err=%v", page, err)
		}
		if !slices.Equal(checked, []string{"exact", "folder/a", "folder/b"}) {
			t.Fatalf("application received excluded candidates: %v", checked)
		}
	}
}

func TestLiveScopedSearchUsesPathIndexRange(t *testing.T) {
	s, repo, base := searchUsageFixture(t)
	ctx := t.Context()
	_, err := s.pool.Exec(ctx, `INSERT INTO assets(id,repo_id,blob_id,path,size_bytes,sha256,sha1,md5)
		SELECT gen_random_uuid(),$1,$2,
			CASE WHEN i%2=0 THEN 'visible/private/' ELSE '/visible/private/' END || lpad(i::text,6,'0'),
			0,'','','' FROM generate_series(1,30000) i`, repo.ID, base.BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, "ANALYZE assets"); err != nil {
		t.Fatal(err)
	}
	scope := spi.AssetSearchScope{Repository: repo.ID, Paths: []spi.AssetSearchGrantPath{{
		Selector: &spi.AssetSearchPathRule{Value: "/visible/", Canonical: true},
		Prefixes: []spi.AssetSearchPathRule{{Value: "visible/allowed/"}},
	}}}
	sql, args := searchCandidateSQL(spi.AssetSearchFilters{}, scope, searchPosition{}, 129)
	var result []byte
	if err := s.pool.QueryRow(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+sql, args...).Scan(&result); err != nil {
		t.Fatal(err)
	}
	type planNode struct {
		Kind      string     `json:"Node Type"`
		Relation  string     `json:"Relation Name"`
		IndexName string     `json:"Index Name"`
		IndexCond string     `json:"Index Cond"`
		Rows      int        `json:"Actual Rows"`
		Loops     int        `json:"Actual Loops"`
		Removed   int        `json:"Rows Removed by Filter"`
		Plans     []planNode `json:"Plans"`
	}
	var plans []struct{ Plan planNode }
	if err := json.Unmarshal(result, &plans); err != nil {
		t.Fatal(err)
	}
	var rangeScan bool
	var inspect func(planNode)
	inspect = func(node planNode) {
		scanned := node.Rows*max(node.Loops, 1) + node.Removed
		if (node.Relation == "assets" || strings.Contains(node.IndexName, "assets")) && (node.Kind == "Seq Scan" || scanned > 129) {
			t.Fatalf("candidate lookup scanned private rows: %s", result)
		}
		if strings.Contains(node.IndexCond, "repo_id") && strings.Contains(node.IndexCond, "path ~>=~") && strings.Contains(node.IndexCond, "path ~<~") {
			rangeScan = true
		}
		for _, child := range node.Plans {
			inspect(child)
		}
	}
	if len(plans) != 1 || plans[0].Plan.Rows != 0 {
		t.Fatalf("expected zero candidate rows: %s", result)
	}
	inspect(plans[0].Plan)
	if !rangeScan {
		t.Fatalf("expected an index condition on the repository and asset path range: %s", result)
	}
}

func searchUsageFixture(t *testing.T) (*Store, domain.Repository, domain.Asset) {
	t.Helper()
	dsn := blobTestDSN()
	if dsn == "" {
		dsn = os.Getenv("ARKA_E2E_DATABASE_URL")
	}
	return usageFixtureForDSN(t, dsn)
}

func TestLivePrimaryAssetSearchFiltersBeforePaging(t *testing.T) {
	s, repo, base := searchUsageFixture(t)
	ctx := t.Context()
	for _, path := range []string{"blobs/pipeone-layer", "manifests/digests/pipeone/sha256:raw", "manifests/tags/pipeone/1", "manifests/tags/pipeone/2"} {
		a := base
		a.ID = domain.AssetID{}
		a.Path = path
		if _, err := s.UpsertAsset(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	actor := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
	primary := map[string]string{repo.Format: "manifests/tags/"}
	for _, q := range []string{"", "pipeone"} {
		f := spi.AssetSearchFilters{Query: q, PrimaryPathPrefixes: primary}
		for i, expected := range []string{"manifests/tags/pipeone/1", "manifests/tags/pipeone/2"} {
			page, err := s.SearchCatalogPage(ctx, actor, "", repo.Name, f, 1, i)
			if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].Asset.Path != expected {
				t.Fatalf("q=%q offset=%d: page=%+v err=%v", q, i, page, err)
			}
		}
	}
	full, err := s.SearchCatalogPage(ctx, actor, "", repo.Name, spi.AssetSearchFilters{Query: "pipeone"}, 1, 0)
	if err != nil || full.Total != 4 || len(full.Items) != 1 || full.Items[0].Asset.Path != "blobs/pipeone-layer" {
		t.Fatalf("all assets: page=%+v err=%v", full, err)
	}
}

func TestLiveGlobalSearchVersionAndTimeOrdering(t *testing.T) {
	s, repo, base := searchUsageFixture(t)
	ctx := t.Context()
	table := []struct {
		path, version string
		age           int
	}{
		{"sample-01-low", "2.9.0", 1},
		{"sample-02-rc2", "2.10.0-rc.2", 1},
		{"sample-03-rc10", "2.10.0-rc.10", 2},
		{"sample-04-old", "2.10.0", 11},
		{"sample-05-new", "v2.10.0", 7},
		{"sample-06-pr", "2.10.1-dev.1", 10},
		{"sample-07-noversion", "", 4},
		{"sample-08-latest", "latest", 3},
	}
	for _, x := range table {
		a := base
		a.ID = domain.AssetID{}
		a.Path = x.path
		if x.version != "" {
			artifact, err := s.UpsertArtifact(ctx, domain.Artifact{RepoID: repo.ID, Name: "sample", Version: x.version})
			if err != nil {
				t.Fatal(err)
			}
			a.ArtifactID = &artifact.ID
		}
		saved, err := s.UpsertAsset(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.pool.Exec(ctx, "UPDATE assets SET updated_at=NOW()-make_interval(days=>$1) WHERE id=$2", x.age, saved.ID); err != nil {
			t.Fatal(err)
		}
	}
	admin := domain.Principal{Authenticated: true, Role: domain.RoleAdmin}
	filters := spi.AssetSearchFilters{Query: "sample", VersionFirst: true}
	want := []string{"sample-06-pr", "sample-05-new", "sample-04-old", "sample-03-rc10", "sample-02-rc2", "sample-01-low", "sample-08-latest", "sample-07-noversion"}
	paths := func(items []spi.AssetSearchMatch) []string {
		t.Helper()
		result := make([]string, 0, len(items))
		for _, m := range items {
			result = append(result, m.Asset.Path)
		}
		return result
	}
	for offset := 0; offset < len(want); offset += 2 {
		got, err := s.SearchCatalogPage(ctx, admin, "", repo.Name, filters, 2, offset)
		if err != nil || got.Total != 8 || !slices.Equal(paths(got.Items), want[offset:offset+2]) {
			t.Fatalf("offset %d: %v (total %d, error %v)", offset, paths(got.Items), got.Total, err)
		}
	}
	scoped, err := s.SearchScopedAssetsPage(ctx, spi.ScopedAssetSearch{
		Scopes: []spi.AssetSearchScope{{Repository: repo.ID}}, Filters: filters, Limit: 2, Offset: 2,
		Allow: func(_ domain.RepoID, path string) bool { return path != want[0] },
	})
	if err != nil || scoped.Total != 7 || !slices.Equal(paths(scoped.Items), want[3:5]) {
		t.Fatalf("scoped order/exclusion: %v (total %d, error %v)", paths(scoped.Items), scoped.Total, err)
	}
}
