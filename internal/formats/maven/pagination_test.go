package maven

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type paginationStore struct {
	spi.Store
	spi.RBACGrantStore
	repo     domain.Repository
	paths    []string
	grants   []domain.Grant
	pages    int
	nextPage func() error
}

func (s *paginationStore) GetRepository(context.Context, domain.RepoID) (domain.Repository, error) {
	return s.repo, nil
}

func (*paginationStore) GetAssetByPath(context.Context, domain.RepoID, string) (domain.Asset, error) {
	return domain.Asset{}, domain.NotFound("no stored metadata")
}

func (s *paginationStore) ListEffectiveUserRepoGrants(context.Context, domain.UserID, domain.RepoID) ([]domain.Grant, error) {
	return s.grants, nil
}

func (s *paginationStore) ScanAssetsAfter(_ context.Context, id domain.RepoID, prefix, after string, limit int) ([]domain.Asset, error) {
	if limit < 1 || limit > 256 {
		return nil, fmt.Errorf("unexpected page size %d", limit)
	}
	s.pages++
	if after != "" && s.nextPage != nil {
		return nil, s.nextPage()
	}
	start := sort.Search(len(s.paths), func(i int) bool { return s.paths[i] >= prefix && s.paths[i] > after })
	var page []domain.Asset
	for _, p := range s.paths[start:min(len(s.paths), start+limit)] {
		if !strings.HasPrefix(p, prefix) {
			break
		}
		page = append(page, domain.Asset{RepoID: id, Path: p, CreatedAt: time.Unix(1, 0)})
	}
	return page, nil
}

func paginationRequest(t *testing.T, d *Driver, store *paginationStore, p string) *httptest.ResponseRecorder {
	t.Helper()
	slices.Sort(store.paths)
	reg := spi.NewFormatRegistry()
	reg.MustRegister(d)
	rt := core.NewKernel(core.KernelOptions{Store: store, Formats: reg, Auth: auth.NewService(store, "", 0)})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	principal := domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
	ctx := rt.ProtocolAssetContext(auth.WithPrincipal(t.Context(), principal), store.repo, p)
	before := store.pages
	rec := httptest.NewRecorder()
	d.Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+p, nil),
		spi.ProtocolRequest{Repository: store.repo, Principal: principal, RelPath: p}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", p, rec.Code, rec.Body.String())
	}
	if store.pages-before < 2 {
		t.Fatalf("GET %s did not traverse multiple asset pages", p)
	}
	return rec
}

func TestHostedMetadataPaginatesVisibleAssets(t *testing.T) {
	const prefix = "com/acme/demo/"
	const metadata = prefix + "maven-metadata.xml"
	s := &paginationStore{repo: domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true}}
	for i := range 2000 {
		s.paths = append(s.paths, fmt.Sprintf("%s1.0.0/demo-1.0.0-%04d.jar", prefix, i))
	}
	s.paths = append(s.paths, prefix+"2.0.0/demo-2.0.0.pom", prefix+"9.0.0/demo-9.0.0.pom")
	for _, p := range []string{metadata, prefix + "1.0.0/", prefix + "2.0.0/"} {
		s.grants = append(s.grants, domain.Grant{Permission: domain.PermRead, PathPrefix: p})
	}
	body := paginationRequest(t, New(), s, metadata).Body.Bytes()
	meta, err := ParseMavenMetadata(body)
	if err != nil || !slices.Equal(meta.Versioning.Versions, []string{"1.0.0", "2.0.0"}) || meta.Versioning.Latest != "2.0.0" {
		t.Fatalf("unexpected metadata (%v): %s", err, body)
	}
}

type reindexRuntime struct {
	*core.Kernel
	blobs *mockMavenRuntime
}

func (r reindexRuntime) GetAsset(ctx context.Context, repo domain.Repository, p string) (domain.Asset, io.ReadCloser, error) {
	return r.blobs.GetAsset(ctx, repo, p)
}

func (r reindexRuntime) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	return r.blobs.PutAsset(ctx, req)
}

func TestReindexedMetadataHidesUnauthorizedVersions(t *testing.T) {
	const prefix = "com/acme/demo/"
	const metadata = prefix + "maven-metadata.xml"
	repo := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true}
	store := &paginationStore{repo: repo, paths: []string{prefix + "1.0/demo-1.0.pom", prefix + "2.0/demo-2.0.pom"}}
	for _, p := range []string{metadata, prefix + "1.0/"} {
		store.grants = append(store.grants, domain.Grant{Permission: domain.PermRead, PathPrefix: p})
	}

	d := New()
	reg := spi.NewFormatRegistry()
	reg.MustRegister(d)
	rt := reindexRuntime{
		Kernel: core.NewKernel(core.KernelOptions{Store: store, Formats: reg, Auth: auth.NewService(store, "", 0)}),
		blobs:  newMockMavenRuntime(),
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	res, err := d.ReindexRepository(t.Context(), rt, repo)
	if err != nil || res.ArtifactsIndexed != 2 {
		t.Fatalf("reindex: %+v, %v", res, err)
	}
	raw := rt.blobs.assets[repo.ID][metadata].data
	saved, err := ParseMavenMetadata(raw)
	if err != nil || saved.Versioning.Latest != "2.0" {
		t.Fatalf("fixture metadata did not include 2.0: %s (%v)", raw, err)
	}

	p := domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
	ctx := rt.ProtocolAssetContext(auth.WithPrincipal(t.Context(), p), repo, metadata)
	rec := httptest.NewRecorder()
	d.Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+metadata, nil),
		spi.ProtocolRequest{Repository: repo, Principal: p, RelPath: metadata}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET metadata: %d %s", rec.Code, rec.Body.String())
	}
	got, err := ParseMavenMetadata(rec.Body.Bytes())
	if err != nil || !slices.Equal(got.Versioning.Versions, []string{"1.0"}) || got.Versioning.Latest != "1.0" || got.Versioning.Release != "1.0" {
		t.Fatalf("unexpected scoped metadata: %s (%v)", rec.Body.String(), err)
	}
}

func TestMetadataEndpointsRejectSecondPageFailures(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true, AnonymousRead: true}
	addressed := repo

	for _, route := range []string{"com/acme/demo/maven-metadata.xml"} {
		for _, failure := range []struct {
			name   string
			err    error
			status int
		}{
			{"storage", domain.StorageError("second page unavailable", nil), http.StatusServiceUnavailable},
			{"partial not found", domain.NotFound("repository vanished"), http.StatusServiceUnavailable},
			{"canceled", context.Canceled, http.StatusInternalServerError},
		} {
			t.Run(route+"/"+failure.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				store := &paginationStore{repo: repo, nextPage: func() error {
					if failure.err == context.Canceled {
						cancel()
						return nil
					}
					return failure.err
				}}
				for i := range 250 {
					store.paths = append(store.paths, fmt.Sprintf("com/acme/demo/1.0/demo-1.0-%03d.pom", i))
				}
				k := core.NewKernel(core.KernelOptions{Store: store, Auth: auth.NewService(store, "", 0)})
				t.Cleanup(func() { _ = k.Shutdown(context.Background()) })
				rt := reindexRuntime{Kernel: k, blobs: newMockMavenRuntime()}
				rt.blobs.putWithTime(repo, route, "application/xml",
					[]byte("<metadata><versioning><versions><version>1.0</version></versions></versioning></metadata>"), time.Unix(1, 0))
				rec := httptest.NewRecorder()
				New().Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+route, nil),
					spi.ProtocolRequest{Repository: addressed, RelPath: route}, rt)
				if rec.Code != failure.status || store.pages != 2 {
					t.Fatalf("GET %s: status %d, pages %d, body %s", route, rec.Code, store.pages, rec.Body.String())
				}
			})
		}
	}
}

func TestScopedSnapshotMetadataAndChecksums(t *testing.T) {
	const dir = "com/acme/demo/1.1-SNAPSHOT/"
	const metaPath = dir + "maven-metadata.xml"
	const older = "1.1-20260101.120000-2"
	const latest = "1.1-20260101.120000-10"
	const restricted = "1.1-20260102.120000-1"
	repo := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true}
	for _, tc := range []struct {
		name, newest string
		grants       []string
		build        uint64
	}{
		{"version prefix", restricted, []string{dir}, 1},
		{"individual files", latest, []string{metaPath + "*", dir + "demo-" + older + "*", dir + "demo-" + latest + "*"}, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &paginationStore{repo: repo, paths: []string{
				dir + "demo-" + older + ".jar", dir + "demo-" + older + ".pom",
				dir + "demo-" + latest + ".jar", dir + "demo-" + latest + "-sources.jar",
				dir + "demo-" + restricted + "-tests.jar",
				dir + "demo-1.1-20270101.120000-1.jar.sha1",
				dir + "nested/demo-1.1-20280101.120000-1.jar",
				"com/acme/demo/2.0-SNAPSHOT/demo-2.0-20290101.120000-1.jar",
			}}
			slices.Sort(store.paths)
			for _, p := range tc.grants {
				store.grants = append(store.grants, domain.Grant{Permission: domain.PermRead, PathPrefix: p})
			}
			d := New()
			reg := spi.NewFormatRegistry()
			reg.MustRegister(d)
			rt := reindexRuntime{
				Kernel: core.NewKernel(core.KernelOptions{Store: store, Formats: reg, Auth: auth.NewService(store, "", 0)}),
				blobs:  newMockMavenRuntime(),
			}
			t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
			rt.blobs.putWithTime(repo, metaPath, "application/xml", []byte(
				"<metadata><version>1.1-SNAPSHOT</version><versioning><versions><version>2.0-SNAPSHOT</version></versions></versioning></metadata>"), time.Unix(1, 0))
			principal := domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
			request := func(method, p string) *httptest.ResponseRecorder {
				t.Helper()
				ctx := rt.ProtocolAssetContext(auth.WithPrincipal(t.Context(), principal), repo, p)
				rec := httptest.NewRecorder()
				d.Serve(rec, httptest.NewRequestWithContext(ctx, method, "/"+p, nil),
					spi.ProtocolRequest{Repository: repo, Principal: principal, RelPath: p}, rt)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s %s: %d %s", method, p, rec.Code, rec.Body.String())
				}
				return rec
			}

			raw := request(http.MethodGet, metaPath).Body.Bytes()
			meta, err := ParseMavenMetadata(raw)
			if err != nil || meta.GroupID != "com.acme" || meta.ArtifactID != "demo" || meta.Version != "1.1-SNAPSHOT" {
				t.Fatalf("unexpected snapshot metadata: %s (%v)", raw, err)
			}
			v := meta.Versioning
			stamp := strings.TrimSuffix(strings.TrimPrefix(tc.newest, "1.1-"), fmt.Sprintf("-%d", tc.build))
			if v.Snapshot == nil || v.Snapshot.Timestamp != stamp || v.Snapshot.BuildNumber != tc.build ||
				v.LastUpdated != strings.ReplaceAll(stamp, ".", "") || len(v.Versions) != 0 || v.Latest != "" || v.Release != "" {
				t.Fatalf("unexpected versioning: %+v", v)
			}
			want := map[[2]string]string{{"jar", ""}: latest, {"pom", ""}: older, {"jar", "sources"}: latest}
			if tc.name == "version prefix" {
				want[[2]string{"jar", "tests"}] = restricted
			}
			for _, entry := range v.SnapshotVersions {
				key := [2]string{entry.Extension, entry.Classifier}
				if value := want[key]; value == "" || entry.Value != value {
					t.Fatalf("unexpected snapshot entry: %+v", entry)
				}
				delete(want, key)
			}
			if len(want) != 0 {
				t.Fatalf("missing snapshot entries: %v", want)
			}
			for suffix, expected := range map[string]string{
				"": string(raw), ".md5": fmt.Sprintf("%x", md5.Sum(raw)), ".sha1": fmt.Sprintf("%x", sha1.Sum(raw)),
				".sha256": fmt.Sprintf("%x", sha256.Sum256(raw)), ".sha512": fmt.Sprintf("%x", sha512.Sum512(raw)),
			} {
				p := metaPath + suffix
				if body := request(http.MethodGet, p).Body.String(); body != expected {
					t.Fatalf("GET %s returned %q", p, body)
				}
				if head := request(http.MethodHead, p); head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(len(expected)) {
					t.Fatalf("HEAD %s returned headers %v and %d body bytes", p, head.Header(), head.Body.Len())
				}
			}
		})
	}
}

type snapshotGroupStore struct {
	*paginationStore
	members map[domain.RepoID]*paginationStore
}

func (s snapshotGroupStore) GetRepository(ctx context.Context, id domain.RepoID) (domain.Repository, error) {
	if member := s.members[id]; member != nil {
		return member.GetRepository(ctx, id)
	}
	return s.paginationStore.GetRepository(ctx, id)
}

func (s snapshotGroupStore) ScanAssetsAfter(ctx context.Context, id domain.RepoID, prefix, after string, limit int) ([]domain.Asset, error) {
	return s.members[id].ScanAssetsAfter(ctx, id, prefix, after, limit)
}

func TestGroupMergesScopedSnapshotMetadataAcrossMembers(t *testing.T) {
	const dir = "com/acme/demo/1.1-SNAPSHOT/"
	const p = dir + "maven-metadata.xml"
	const build1 = "1.1-20260101.120000-1"
	const build2 = "1.1-20260102.120000-2"
	first := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true}
	second := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true}
	group := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeGroup, Online: true, MemberIDs: []domain.RepoID{first.ID, second.ID}}
	store := snapshotGroupStore{
		paginationStore: &paginationStore{repo: group},
		members: map[domain.RepoID]*paginationStore{
			first.ID: {repo: first, paths: []string{dir + "demo-" + build1 + ".jar", dir + "demo-" + build1 + ".pom"}},
			second.ID: {repo: second, paths: []string{dir + "demo-" + build2 + "-sources.jar", dir + "demo-" + build2 + ".pom",
				dir + "demo-1.1-20270101.120000-3.jar"}},
		},
	}
	for _, prefix := range []string{p, dir + "demo-" + build1 + "*", dir + "demo-" + build2 + "*"} {
		store.grants = append(store.grants, domain.Grant{Permission: domain.PermRead, PathPrefix: prefix})
	}
	d := New()
	reg := spi.NewFormatRegistry()
	reg.MustRegister(d)
	rt := core.NewKernel(core.KernelOptions{Store: store, Formats: reg, Auth: auth.NewService(store, "", 0)})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	principal := domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
	ctx := rt.ProtocolAssetContext(auth.WithPrincipal(t.Context(), principal), group, p)
	rec := httptest.NewRecorder()
	d.Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+p, nil),
		spi.ProtocolRequest{Repository: group, Principal: principal, RelPath: p}, rt)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET group snapshot: %d %s", rec.Code, rec.Body.String())
	}
	meta, err := ParseMavenMetadata(rec.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	v := meta.Versioning
	want := []MavenSnapshotVersion{
		{Extension: "jar", Value: build1, Updated: "20260101120000"},
		{Extension: "jar", Classifier: "sources", Value: build2, Updated: "20260102120000"},
		{Extension: "pom", Value: build2, Updated: "20260102120000"},
	}
	if meta.Version != "1.1-SNAPSHOT" || v.Snapshot == nil || *v.Snapshot != (MavenSnapshot{Timestamp: "20260102.120000", BuildNumber: 2}) ||
		v.LastUpdated != "20260102120000" || !slices.Equal(v.SnapshotVersions, want) {
		t.Fatalf("unexpected merged group snapshot: %s", rec.Body.String())
	}
}

func TestScopedSnapshotPathRequiresVersionOrArtifactLayout(t *testing.T) {
	const dir = "com/acme/demo/1.1-SNAPSHOT/"
	const p = dir + "maven-metadata.xml"
	repo := domain.Repository{ID: domain.NewRepoID(), Format: "maven", Type: domain.RepoTypeHosted, Online: true}
	for _, tc := range []struct {
		name, file, version string
		status              int
	}{
		{"snapshot with only unrelated child visible", "nested/demo-1.1-20260101.120000-1.jar", "", http.StatusNotFound},
		{"artifact ID ending in SNAPSHOT", "2.0/1.1-SNAPSHOT-2.0.pom", "2.0", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &paginationStore{
				repo:  repo,
				paths: []string{dir + "demo-1.1-20260101.120000-1.jar", dir + tc.file},
				grants: []domain.Grant{
					{Permission: domain.PermRead, PathPrefix: p},
					{Permission: domain.PermRead, PathPrefix: dir + tc.file},
				},
			}
			slices.Sort(store.paths)
			d := New()
			reg := spi.NewFormatRegistry()
			reg.MustRegister(d)
			rt := core.NewKernel(core.KernelOptions{Store: store, Formats: reg, Auth: auth.NewService(store, "", 0)})
			t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
			principal := domain.Principal{UserID: domain.NewUserID(), Authenticated: true}
			ctx := rt.ProtocolAssetContext(auth.WithPrincipal(t.Context(), principal), repo, p)
			rec := httptest.NewRecorder()
			d.Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+p, nil),
				spi.ProtocolRequest{Repository: repo, Principal: principal, RelPath: p}, rt)
			if rec.Code != tc.status {
				t.Fatalf("GET metadata: %d %s", rec.Code, rec.Body.String())
			}
			if tc.status == http.StatusOK {
				meta, err := ParseMavenMetadata(rec.Body.Bytes())
				if err != nil || meta.ArtifactID != "1.1-SNAPSHOT" || meta.Versioning.Release != tc.version {
					t.Fatalf("unexpected artifact metadata: %s (%v)", rec.Body.String(), err)
				}
			}
		})
	}
}

func TestSnapshotMetadataMergeTrimsWhitespace(t *testing.T) {
	inv := newSnapshotMetadataInventory("com/acme/demo/1.1-SNAPSHOT/maven-metadata.xml")
	inv.merge(&MavenMetadata{
		Version: " 1.1-SNAPSHOT ",
		Versioning: MavenVersioning{
			SnapshotVersions: []MavenSnapshotVersion{
				{Extension: " jar ", Classifier: " sources ", Value: " 1.1-20260102.120000-2 ", Updated: " 20260102120000 "},
				{Extension: "pom", Value: "1.1-20260101.120000-1", Updated: "20260101120000"},
			},
		},
	})
	meta := inv.metadata()
	want := []MavenSnapshotVersion{
		{Classifier: "sources", Extension: "jar", Value: "1.1-20260102.120000-2", Updated: "20260102120000"},
		{Extension: "pom", Value: "1.1-20260101.120000-1", Updated: "20260101120000"},
	}
	if meta.Versioning.Snapshot == nil || meta.Versioning.Snapshot.BuildNumber != 2 || !slices.Equal(meta.Versioning.SnapshotVersions, want) {
		t.Fatalf("unexpected trimmed snapshot merge: %+v", meta.Versioning)
	}
}
