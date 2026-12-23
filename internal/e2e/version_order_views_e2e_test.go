package e2e

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/formats/alpine"
	"github.com/ccsert/arka/internal/formats/ansible"
	"github.com/ccsert/arka/internal/formats/apt"
	"github.com/ccsert/arka/internal/formats/cargo"
	"github.com/ccsert/arka/internal/formats/cocoapods"
	"github.com/ccsert/arka/internal/formats/composer"
	"github.com/ccsert/arka/internal/formats/conan"
	"github.com/ccsert/arka/internal/formats/conda"
	"github.com/ccsert/arka/internal/formats/cran"
	"github.com/ccsert/arka/internal/formats/gitlfs"
	"github.com/ccsert/arka/internal/formats/golang"
	"github.com/ccsert/arka/internal/formats/helm"
	"github.com/ccsert/arka/internal/formats/hex"
	"github.com/ccsert/arka/internal/formats/huggingface"
	"github.com/ccsert/arka/internal/formats/maven"
	"github.com/ccsert/arka/internal/formats/npm"
	"github.com/ccsert/arka/internal/formats/nuget"
	"github.com/ccsert/arka/internal/formats/oci"
	"github.com/ccsert/arka/internal/formats/ohpm"
	"github.com/ccsert/arka/internal/formats/pub"
	"github.com/ccsert/arka/internal/formats/pypi"
	"github.com/ccsert/arka/internal/formats/raw"
	"github.com/ccsert/arka/internal/formats/rpm"
	"github.com/ccsert/arka/internal/formats/rubygems"
	"github.com/ccsert/arka/internal/formats/swift"
	"github.com/ccsert/arka/internal/formats/terraform"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

// Test 24 format catalog shapes using stored coordinate rows, not
// hand-inferred filename sorting. Git LFS and OCI have separate cases. Include unversioned sidecars and over one
// page of versions, so local top-N reordering cannot pass this test.
func TestLivePostgresVersionOrderAcrossViews(t *testing.T) {
	drivers := catalogDrivers()
	f := newV10Fixture(t, "arka-version-views", drivers...)
	c := f.server(t)
	for _, fixture := range []struct {
		format, prefix string
		path           func(string) string
	}{
		{"npm", "@team/api/-/", func(v string) string { return "@team/api/-/api-" + v + ".tgz" }},
		{"maven", "cn/team/api/", func(v string) string { return "cn/team/api/" + v + "/api-" + v + ".jar" }},
		{"pypi", "packages/api/", func(v string) string { return "packages/api/" + v + "/api-" + v + "-py3-none-any.whl" }},
		{"conan", "v2/conans/api/", func(v string) string { return "v2/conans/api/" + v + "/_/_/revisions/r/files/conanfile.py" }},
		{"cargo", "api/", func(v string) string { return "api/api-" + v + ".crate" }},
		{"raw", "files/", func(v string) string { return "files/api-" + v + ".zip" }},
		{"alpine", "v3.20/main/noarch/", func(v string) string { return "v3.20/main/noarch/api-" + v + ".apk" }},
		{"ansible", "collections/team/api/", func(v string) string { return "collections/team/api/" + v + "/team-api-" + v + ".tar.gz" }},
		{"apt", "pool/main/", func(v string) string { return "pool/main/api_" + v + "_amd64.deb" }},
		{"cocoapods", "pods/api/", func(v string) string { return "pods/api/" + v + "/api-" + v + ".tar.gz" }},
		{"composer", "dists/team/api/", func(v string) string { return "dists/team/api/" + v + ".zip" }},
		{"conda", "noarch/", func(v string) string { return "noarch/api-" + v + "-py_0.conda" }},
		{"cran", "src/contrib/", func(v string) string { return "src/contrib/api_" + v + ".tar.gz" }},
		{"go", "example.test/api/@v/", func(v string) string { return "example.test/api/@v/v" + v + ".zip" }},
		{"helm", "charts/", func(v string) string { return "charts/api-" + v + ".tgz" }},
		{"hex", "tarballs/", func(v string) string { return "tarballs/api-" + v + ".tar" }},
		{"huggingface", "models/team/api/resolve/", func(v string) string { return "models/team/api/resolve/" + v + "/nested/tokenizer.json" }},
		{"nuget", "v3-flatcontainer/api/", func(v string) string { return "v3-flatcontainer/api/" + v + "/api." + v + ".nupkg" }},
		{"ohpm", "@team/api/-/", func(v string) string { return "@team/api/-/api-" + v + ".har" }},
		{"pub", "packages/api/versions/", func(v string) string { return "packages/api/versions/" + v + ".tar.gz" }},
		{"rpm", "packages/noarch/", func(v string) string { return "packages/noarch/api-" + v + ".noarch.rpm" }},
		{"rubygems", "gems/", func(v string) string { return "gems/api-" + v + ".gem" }},
		{"swift", "packages/team/api/", func(v string) string { return "packages/team/api/" + v + "/api-" + v + ".zip" }},
		{"terraform", "modules/team/api/aws/", func(v string) string { return "modules/team/api/aws/" + v + "/api.zip" }},
	} {
		t.Run(fixture.format, func(t *testing.T) {
			repo, err := c.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "order-" + fixture.format, Format: fixture.format, Type: "hosted"})
			mustV10(t, err)
			id, err := domain.ParseRepoID(repo.ID)
			mustV10(t, err)
			payload := []byte("sort:" + f.namespace + fixture.format)
			blob, err := f.store.UpsertBlob(f.ctx, domain.Blob{PoolID: f.pool.ID, SHA256: sha256Hex(payload), SizeBytes: int64(len(payload))})
			mustV10(t, err)
			versions := []string{"2.10.0", "2.9.0", "1.0.0", "1.0.0-rc.100", "1.0.0-rc.10", "1.0.0-rc.2", "1.0.0-rc.001", "0.9.0"}
			switch fixture.format {
			case "apt":
				versions = []string{"1:1.0-1", "2.0-1", "2.0~rc10-1", "2.0~rc2-1"}
			case "rpm":
				versions = []string{"1:1.0-1", "2.0-10", "2.0-2", "2.0~rc2-1"}
			case "alpine":
				versions = []string{"2.0-r10", "2.0-r2", "2.0_rc10-r0", "2.0_rc2-r0"}
			case "pypi":
				versions = []string{"1!1.0", "2.0.post1", "2.0+linux.10", "2.0+linux.2", "2.0", "2.0rc10", "2.0rc2", "2.0.dev1"}
			case "maven":
				versions = []string{"1.0-sp1", "1.0.Final", "1.0-SNAPSHOT", "1.0-rc10", "1.0-rc2"}
			case "conda":
				versions = []string{"1!1.0", "2.0", "2.0rc10", "2.0rc2"}
			case "composer":
				versions = []string{"1.0.0-p1", "1.0.0", "1.0.0-RC10", "1.0.0-RC2", "dev-main"}
			case "cran":
				versions = []string{"1.2-10", "1.2-2", "1.2-1", "1.2"}
			case "rubygems", "cocoapods":
				versions = []string{"1.0", "1.0.beta.10", "1.0.beta.2", "1.0.a10", "1.0.a2"}
			case "nuget":
				versions = []string{"1.2.3.10", "1.2.3.2", "1.2.3", "1.2.3-RC.2"}
			case "pub":
				versions = []string{"1.0.0", "1.0.0-rc.100", "1.0.0-rc.10", "1.0.0-rc.2"}
			case "huggingface":
				versions = []string{"v10", "main", "v2", "branch"}
			}
			for i, v := range versions {
				art, err := f.store.UpsertArtifact(f.ctx, domain.Artifact{RepoID: id, Namespace: "team", Name: "api", Version: v})
				mustV10(t, err)
				_, err = f.store.UpsertAsset(f.ctx, domain.Asset{RepoID: id, ArtifactID: &art.ID, BlobID: blob.ID, Path: fixture.path(v), SHA256: blob.SHA256, SizeBytes: int64(len(payload))})
				mustV10(t, err)
				// Reverse time order deliberately.
				_, err = f.store.Pool().Exec(f.ctx, `UPDATE artifacts SET updated_at=now()+($2::int * interval '1 second') WHERE id=$1`, art.ID, i)
				mustV10(t, err)
				_, err = f.store.Pool().Exec(f.ctx, `UPDATE assets SET updated_at=now()+($3::int * interval '1 second') WHERE repo_id=$1 AND path=$2`, id, fixture.path(v), i)
				mustV10(t, err)
			}
			if fixture.format == "raw" || fixture.format == "huggingface" {
				slices.Reverse(versions)
			}
			var wantFiles []string
			var wantDirs []string
			for _, v := range versions {
				p := fixture.path(v)
				wantFiles = append(wantFiles, p)
				rest := strings.TrimPrefix(p, fixture.prefix)
				if dir, _, has := strings.Cut(rest, "/"); has {
					wantDirs = append(wantDirs, dir)
				}
			}
			// A versionless artifact metadata/sidecar cannot suppress the version of
			// its sibling directory (Maven checksums are a common real example).
			if len(wantDirs) > 0 && fixture.format != "huggingface" {
				_, err = f.store.UpsertAsset(f.ctx, domain.Asset{RepoID: id, BlobID: blob.ID, Path: fixture.path(versions[0]) + ".sha256", SHA256: blob.SHA256, SizeBytes: int64(len(payload))})
				mustV10(t, err)
				wantFiles = append(wantFiles, fixture.path(versions[0])+".sha256")
			}
			var files, dirs []string
			cursor := ""
			for i := 0; i < 8; i++ {
				got, err := c.BrowseRepositoryTree(f.ctx, repo.ID, &client.BrowseRepositoryTreeParams{Prefix: &fixture.prefix, Limit: new(3), Order: new("version"), Cursor: &cursor})
				mustV10(t, err)
				for _, d := range got.Directories {
					dirs = append(dirs, d.Name)
				}
				for _, a := range got.Files {
					files = append(files, a.Path)
				}
				if !got.HasMore {
					break
				}
				if cursor == got.NextCursor {
					t.Fatal("cursor stalled")
				}
				cursor = got.NextCursor
			}
			if len(wantDirs) > 0 {
				if !slices.Equal(dirs, wantDirs) {
					t.Fatalf("directory order got %v want %v", dirs, wantDirs)
				}
			} else if !slices.Equal(files, wantFiles) {
				t.Fatalf("file order got %v want %v", files, wantFiles)
			}
			var listed []string
			for offset := 0; offset < len(wantFiles); offset += 3 {
				page, err := c.ListRepositoryAssets(f.ctx, repo.ID, &client.ListRepositoryAssetsParams{Prefix: &fixture.prefix, Limit: new(3), Offset: &offset, Order: new("version")})
				mustV10(t, err)
				for _, a := range page.Items {
					listed = append(listed, a.Path)
				}
			}
			if !slices.Equal(listed, wantFiles) {
				t.Fatalf("flat list %v want %v", listed, wantFiles)
			}
			// Version list and exact repository search use the same stored coordinate.
			versionsPage, err := c.ListRepositoryArtifacts(f.ctx, repo.ID, &client.ListRepositoryArtifactsParams{ComponentName: new("api"), ComponentNamespace: new("team"), Limit: new(50)})
			mustV10(t, err)
			if len(versionsPage.Items) != len(versions) {
				t.Fatalf("component versions got %d want %d", len(versionsPage.Items), len(versions))
			}
			for i, a := range versionsPage.Items {
				if a.Version != versions[i] {
					t.Fatalf("component[%d] %s want %s", i, a.Version, versions[i])
				}
			}
			var searched []string
			for offset := 0; offset < len(wantFiles); offset += 3 {
				page, err := c.SearchAssets(f.ctx, &client.SearchAssetsParams{Repo: &repo.Name, Order: new("version"), Limit: new(3), Offset: &offset})
				mustV10(t, err)
				for _, a := range page.Items {
					searched = append(searched, a.Path)
				}
			}
			if !slices.Equal(searched, wantFiles) {
				t.Fatalf("search %v want %v", searched, wantFiles)
			}

		})
	}
}

// A production-shaped 428-file npm directory: all 428 orders are compared
// through three independent endpoints and the full page traversal. Optionally
// substitute an operator-provided local version-only sample (not committed).
func TestLivePostgresVersionOrderLargeNPM(t *testing.T) {
	f := newV10Fixture(t, "arka-sort-large", npm.New())
	admin := f.server(t)
	repo, err := admin.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "large-npm", Format: "npm", Type: "hosted"})
	mustV10(t, err)
	id, err := domain.ParseRepoID(repo.ID)
	mustV10(t, err)
	var versions []string
	for i := 1; i <= 428; i++ {
		versions = append(versions, fmt.Sprintf("0.1.0-rc.%d", i))
	}
	if file := os.Getenv("ARKA_SORT_VERSION_SAMPLE"); file != "" {
		data, err := os.ReadFile(file)
		mustV10(t, err)
		versions = strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	payload := []byte("synthetic fixture " + f.namespace)
	blob, err := f.store.UpsertBlob(f.ctx, domain.Blob{PoolID: f.pool.ID, SHA256: sha256Hex(payload), SizeBytes: int64(len(payload))})
	mustV10(t, err)
	const prefix = "@team/api/-/"
	for i, v := range versions {
		art, err := f.store.UpsertArtifact(f.ctx, domain.Artifact{RepoID: id, Namespace: "@team", Name: "api", Version: v})
		mustV10(t, err)
		path := prefix + fmt.Sprintf("api-%04d.tgz", i)
		_, err = f.store.UpsertAsset(f.ctx, domain.Asset{RepoID: id, ArtifactID: &art.ID, BlobID: blob.ID, Path: path, SHA256: blob.SHA256, SizeBytes: int64(len(payload))})
		mustV10(t, err)
	}
	var tree, list, search []string
	cursor := ""
	for i := 0; i < 20; i++ {
		page, err := admin.BrowseRepositoryTree(f.ctx, repo.ID, &client.BrowseRepositoryTreeParams{Order: new("version"), Prefix: new(prefix), Limit: new(100), Cursor: &cursor})
		mustV10(t, err)
		if page.TotalEntries != int64(len(versions)) {
			t.Fatalf("unexpected total %d", page.TotalEntries)
		}
		for _, a := range page.Files {
			tree = append(tree, a.Path)
		}
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	for offset := 0; offset < len(versions); offset += 100 {
		page, err := admin.ListRepositoryAssets(f.ctx, repo.ID, &client.ListRepositoryAssetsParams{Order: new("version"), Prefix: new(prefix), Limit: new(100), Offset: &offset})
		mustV10(t, err)
		for _, a := range page.Items {
			list = append(list, a.Path)
		}
		matches, err := admin.SearchAssets(f.ctx, &client.SearchAssetsParams{Order: new("version"), Repo: &repo.Name, Limit: new(100), Offset: &offset})
		mustV10(t, err)
		for _, a := range matches.Items {
			search = append(search, a.Path)
		}
	}
	if len(tree) != len(versions) || !slices.Equal(tree, list) || !slices.Equal(tree, search) {
		t.Fatalf("428-file tree/list/search mismatch: tree=%d list=%d search=%d", len(tree), len(list), len(search))
	}

	selected := tree[len(tree)-1]
	focused, err := admin.BrowseRepositoryTree(f.ctx, repo.ID, &client.BrowseRepositoryTreeParams{Order: new("version"), Prefix: new(prefix), Limit: new(3), Focus: &selected})
	mustV10(t, err)
	if focused.FocusedFile == nil || focused.FocusedFile.Path != selected || focused.TotalEntries != int64(len(versions)) || len(focused.Files) != 3 {
		t.Fatalf("offpage file locator missing or changed page: %+v", focused)
	}
	parent, err := admin.BrowseRepositoryTree(f.ctx, repo.ID, &client.BrowseRepositoryTreeParams{Order: new("version"), Prefix: new(""), Limit: new(1), Focus: &selected})
	mustV10(t, err)
	if len(parent.Directories) != 1 {
		t.Fatal("selected ancestor missing")
	}
	user, err := admin.CreateUser(f.ctx, api.CreateUserRequest{Username: "limited", Password: "limited-fixture-password", Role: "member"})
	mustV10(t, err)
	_, err = admin.UpsertRepositoryGrant(f.ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID, Permission: "read", PathPrefix: tree[0]})
	mustV10(t, err)
	login, err := admin.Login(f.ctx, api.LoginRequest{Username: "limited", Password: "limited-fixture-password"})
	mustV10(t, err)
	member := client.New(admin.BaseURL, login.Token)
	groups, err := member.ListRepositoryArtifacts(f.ctx, repo.ID, &client.ListRepositoryArtifactsParams{GroupBy: new("component")})
	mustV10(t, err)
	if groups.Total != 1 || len(groups.Items) != 1 {
		t.Fatalf("visible group %+v", groups)
	}
	visible, err := member.ListRepositoryArtifacts(f.ctx, repo.ID, &client.ListRepositoryArtifactsParams{ComponentName: new("api"), ComponentNamespace: new("@team")})
	mustV10(t, err)
	if visible.Total != 1 || len(visible.Items) != 1 || visible.Items[0].ID != groups.Items[0].ID {
		t.Fatalf("hidden releases affected results: %+v", visible)
	}

	blocked, err := member.BrowseRepositoryTree(f.ctx, repo.ID, &client.BrowseRepositoryTreeParams{Order: new("version"), Prefix: new(prefix), Limit: new(1), Focus: &selected})
	mustV10(t, err)
	if blocked.FocusedFile != nil || blocked.FocusedDirectory != nil || blocked.TotalEntries != 1 {
		t.Fatal("position leaked unpermitted asset")
	}
	scopedList, err := member.ListRepositoryAssets(f.ctx, repo.ID, &client.ListRepositoryAssetsParams{Order: new("version"), Prefix: new(prefix), Limit: new(3)})
	mustV10(t, err)
	if scopedList.Total != 1 || len(scopedList.Items) != 1 || scopedList.Items[0].Path != tree[0] {
		t.Fatal("version list leaked or omitted scoped asset")
	}
}

// Git LFS and ordinary Raw files have no logical version. Names that look
// numeric must not beat the actual last-update timestamp in presentation.
func TestLivePostgresVersionlessTreeFallback(t *testing.T) {
	f := newV10Fixture(t, "arka-sort-versionless", raw.New(), gitlfs.New())
	c := f.server(t)
	for _, format := range []string{"raw", "gitlfs"} {
		repo, err := c.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "no-version-" + format, Format: format, Type: "hosted"})
		mustV10(t, err)
		id, err := domain.ParseRepoID(repo.ID)
		mustV10(t, err)
		payload := []byte("no-version" + f.namespace + format)
		blob, err := f.store.UpsertBlob(f.ctx, domain.Blob{PoolID: f.pool.ID, SHA256: sha256Hex(payload), SizeBytes: int64(len(payload))})
		mustV10(t, err)
		for i, path := range []string{"objects/10", "objects/2", "objects/latest"} {
			_, err = f.store.UpsertAsset(f.ctx, domain.Asset{RepoID: id, BlobID: blob.ID, Path: path, SHA256: blob.SHA256, SizeBytes: int64(len(payload))})
			mustV10(t, err)
			_, err = f.store.Pool().Exec(f.ctx, `UPDATE assets SET updated_at=now()+($3::int * interval '1 second') WHERE repo_id=$1 AND path=$2`, id, path, i)
			mustV10(t, err)
		}
		page, err := c.BrowseRepositoryTree(f.ctx, repo.ID, &client.BrowseRepositoryTreeParams{Prefix: new("objects/"), Order: new("version"), Limit: new(3)})
		mustV10(t, err)
		want := []string{"objects/latest", "objects/2", "objects/10"}
		var got []string
		for _, a := range page.Files {
			got = append(got, a.Path)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s fallback: %v", format, got)
		}
	}
}

func catalogDrivers() []spi.FormatDriver {
	return []spi.FormatDriver{oci.New(), gitlfs.New(), npm.New(), maven.New(), pypi.New(), conan.New(), cargo.New(), raw.New(), alpine.New(), ansible.New(), apt.New(), cocoapods.New(), composer.New(), conda.New(), cran.New(), golang.New(), helm.New(), hex.New(), huggingface.New(), nuget.New(), ohpm.New(), pub.New(), rpm.New(), rubygems.New(), swift.New(), terraform.New()}
}

func catalogFixtures(t *testing.T, namespace string) []migrationFormatCase {
	matrix := nexusMigrationFormatCases(t)
	for _, row := range wave4Fixtures(t, namespace) {
		matrix = append(matrix, row.migrationFormatCase)
	}
	for _, row := range wave5Cases(t) {
		fixture := migrationFormatCase{format: row.format, rawFormat: row.alias}
		for _, v := range []string{"1.0.2", "1.0.10"} {
			fixture.assets = append(fixture.assets, sourceMigrationAsset{path: row.binary(v), mediaType: "application/octet-stream", data: row.archive(v, namespace)})
		}
		matrix = append(matrix, fixture)
	}
	return matrix
}

func TestLivePostgresCatalogVisibility(t *testing.T) {
	f := newV10Fixture(t, "arka-catalog-visibility", catalogDrivers()...)
	_, admin, _ := newWave4Server(t, f)
	ctx := f.ctx
	matrix := catalogFixtures(t, f.namespace)
	nexus, _ := serveNexusMigrationMatrix(t, matrix)
	src, err := admin.CreateMigrationSource(ctx, api.CreateMigrationSourceRequest{Name: "catalog", Driver: "nexus3", BaseURL: nexus.URL})
	mustV10(t, err)
	user, err := f.store.CreateUser(ctx, domain.User{ID: domain.NewUserID(), Username: "catalog-reader", Role: domain.RoleMember})
	mustV10(t, err)
	token, _, err := f.auth.IssueSessionToken(user)
	mustV10(t, err)
	reader := client.New(admin.BaseURL, token)
	for _, row := range matrix {
		t.Run(row.format, func(t *testing.T) {
			repo, err := admin.CreateRepository(ctx, api.CreateRepositoryRequest{Name: "catalog-" + row.format, Format: row.format, Type: "hosted"})
			mustV10(t, err)
			job, err := admin.StartMigrationJob(ctx, api.StartMigrationJobRequest{SourceID: src.ID, SourceRepoName: row.format, TargetRepoID: repo.ID})
			mustV10(t, err)
			if done := waitForMigrationJob(t, ctx, admin, job.ID); done.Status != "completed" || done.FailedCount > 0 {
				t.Fatalf("migration: %+v", done)
			}
			primary, err := admin.SearchAssets(ctx, &client.SearchAssetsParams{Repo: &repo.Name, Order: new("version"), View: new("primary")})
			mustV10(t, err)
			want := int64(1)
			switch row.format {
			case "maven", "oci", "nuget", "swift", "cocoapods", "ansible", "cran", "hex":
				want = 2
			}
			if primary.Total != want || len(primary.Items) != int(want) {
				t.Fatalf("primary total=%d want=%d items=%+v", primary.Total, want, primary.Items)
			}
			first := primary.Items[0]
			if row.format == "oci" && first.Version != "latest" || row.format == "maven" && !strings.HasSuffix(first.Path, ".jar") {
				t.Fatalf("default %s", first.Path)
			}
			for _, item := range primary.Items {
				if item.Role != "primary" && item.Role != "variant" || strings.HasSuffix(item.Path, "/attachment") {
					t.Fatalf("unexpected primary: %s", item.Path)
				}
			}
			_, err = admin.UpsertRepositoryGrant(ctx, repo.ID, api.UpsertGrantRequest{UserID: user.ID.String(), Permission: "read", PathPrefix: first.Path})
			mustV10(t, err)
			for _, params := range []*client.ListRepositoryArtifactsParams{{GroupBy: new("component")}, {ComponentName: &first.Name, ComponentNamespace: &first.Namespace}, {}} {
				page, err := reader.ListRepositoryArtifacts(ctx, repo.ID, params)
				mustV10(t, err)
				if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Version != first.Version || page.Items[0].Name != first.Name || len(page.Items[0].Attributes) != 0 {
					t.Fatalf("scoped components %+v want %s", page, first.Path)
				}
			}
			detail, err := reader.GetRepositoryAssetDetail(ctx, repo.ID, &client.GetRepositoryAssetDetailParams{Path: first.Path})
			mustV10(t, err)
			if len(detail.SiblingAssets) > 0 || detail.Artifact == nil {
				t.Fatalf("scoped detail %+v", detail)
			}
			if len(detail.Aliases) > 0 || detail.Withdrawn != nil || len(detail.DependencyNames) > 0 || detail.RequiredSDK != "" {
				t.Fatal("restricted companion metadata exposed")
			}
			if row.format == "npm" || row.format == "ohpm" || row.format == "pub" || row.format == "cargo" {
				full, err := admin.GetRepositoryAssetDetail(ctx, repo.ID, &client.GetRepositoryAssetDetailParams{Path: first.Path})
				mustV10(t, err)
				switch row.format {
				case "npm", "ohpm":
					if !slices.Contains(full.Aliases, "latest") {
						t.Fatalf("missing aliases %v", full.Aliases)
					}
				case "cargo":
					if full.Withdrawn == nil || *full.Withdrawn {
						t.Fatalf("incorrect withdrawal status %v", full.Withdrawn)
					}
				case "pub":
					if full.RequiredSDK == "" || !slices.Contains(full.DependencyNames, "collection") {
						t.Fatalf("missing SDK or dependencies %q %v", full.RequiredSDK, full.DependencyNames)
					}
				}
			}
			if first.DownloadPath != detail.DownloadPath {
				t.Fatalf("search download %q vs detail %q", first.DownloadPath, detail.DownloadPath)
			}
			files, err := admin.ListRepositoryAssets(ctx, repo.ID, &client.ListRepositoryAssetsParams{Order: new("version"), ArtifactID: &detail.Artifact.ID})
			mustV10(t, err)
			if len(files.Items) == 0 || files.Items[0].Path != first.Path {
				t.Fatalf("version selection %+v vs %s", files, first.Path)
			}
			if files.Items[0].DownloadURL != detail.Asset.DownloadURL {
				t.Errorf("file list download %q vs detail %q", files.Items[0].DownloadURL, detail.Asset.DownloadURL)
			}
			prefix := first.Path[:strings.LastIndex(first.Path, "/")+1]
			tree, err := reader.BrowseRepositoryTree(ctx, repo.ID, &client.BrowseRepositoryTreeParams{Prefix: &prefix})
			mustV10(t, err)
			if len(tree.Files) != 1 || tree.Files[0].DownloadURL != detail.Asset.DownloadURL {
				t.Errorf("scoped tree download does not match detail %q", detail.Asset.DownloadURL)
			}
			req, err := http.NewRequestWithContext(ctx, "GET", admin.BaseURL+detail.DownloadPath, nil)
			mustV10(t, err)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Arka-Download", "stream")
			res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
			mustV10(t, err)
			defer res.Body.Close()
			data, err := io.ReadAll(res.Body)
			mustV10(t, err)
			if res.StatusCode != 200 || sha256Hex(data) != first.SHA256 {
				t.Fatalf("download %s status=%d hash mismatch", detail.DownloadPath, res.StatusCode)
			}
		})
	}
}
