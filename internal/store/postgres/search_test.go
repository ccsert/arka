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
