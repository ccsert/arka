package golang

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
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

func TestHostedListAndLatestPaginateVisibleAssets(t *testing.T) {
	const module = "example.com/demo"
	const prefix = module + "/@v/"
	const list = prefix + "list"
	const latest = module + "/@latest"
	s := &paginationStore{repo: domain.Repository{ID: domain.NewRepoID(), Format: "go", Type: domain.RepoTypeHosted, Online: true}}
	var want []string
	for i := range 3334 {
		v := fmt.Sprintf("v0.0.%d", i)
		want = append(want, v)
		for _, ext := range []string{".info", ".mod", ".zip"} {
			s.paths = append(s.paths, prefix+v+ext)
		}
	}
	want = append(want, "v1.0.0", "v1.2.0")
	s.paths = append(s.paths, prefix+"v1.0.0.mod", prefix+"v1.2.0.mod", prefix+"v1.9.0.mod")
	for _, p := range []string{list, latest, prefix + "v0.0.*", prefix + "v1.0.0.mod", prefix + "v1.2.0.mod"} {
		s.grants = append(s.grants, domain.Grant{Permission: domain.PermRead, PathPrefix: p})
	}
	d := New()
	bodyList := paginationRequest(t, d, s, list).Body.String()
	got := strings.Split(strings.TrimSuffix(bodyList, "\n"), "\n")
	if !slices.Equal(got, want) {
		t.Fatalf("version list contained %d entries, ending in %v", len(got), got[max(0, len(got)-3):])
	}
	var info versionInfo
	body := paginationRequest(t, d, s, latest).Body.Bytes()
	if err := json.Unmarshal(body, &info); err != nil || info.Version != "v1.2.0" || info.Time != "1970-01-01T00:00:01Z" {
		t.Fatalf("unexpected latest (%v): %s", err, body)
	}
}

func TestAssetWalkStopsWhenContextIsCanceled(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID()}
	store := &paginationStore{repo: repo}
	for i := range 300 {
		store.paths = append(store.paths, fmt.Sprintf("example.com/demo/@v/v1.0.%03d.mod", i))
	}
	rt := core.NewKernel(core.KernelOptions{Store: store})
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	visited := 0
	err := walkVisibleAssets(ctx, rt, repo, "example.com/demo/@v/", func(domain.Asset) error {
		visited++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) || visited != 1 || store.pages != 1 {
		t.Fatalf("got error %v, visited %d assets across %d pages", err, visited, store.pages)
	}
}

type paginationGroupRuntime struct {
	*core.Kernel
	member domain.Repository
}

func (r paginationGroupRuntime) ResolveGroupMembers(context.Context, domain.Repository, domain.Principal) ([]domain.Repository, error) {
	return []domain.Repository{r.member}, nil
}

func TestMetadataEndpointsRejectSecondPageFailures(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Format: "go", Type: domain.RepoTypeHosted, Online: true, AnonymousRead: true}
	addressed := domain.Repository{ID: domain.NewRepoID(), Format: repo.Format, Type: domain.RepoTypeGroup, Online: true, AnonymousRead: true}

	for _, route := range []string{"example.com/demo/@v/list", "example.com/demo/@latest"} {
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
					store.paths = append(store.paths, fmt.Sprintf("example.com/demo/@v/v1.0.%03d.mod", i))
				}
				k := core.NewKernel(core.KernelOptions{Store: store, Auth: auth.NewService(store, "", 0)})
				t.Cleanup(func() { _ = k.Shutdown(context.Background()) })
				rec := httptest.NewRecorder()
				New().Serve(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+route, nil),
					spi.ProtocolRequest{Repository: addressed, RelPath: route}, paginationGroupRuntime{Kernel: k, member: repo})
				if rec.Code != failure.status || store.pages != 2 {
					t.Fatalf("GET %s: status %d, pages %d, body %s", route, rec.Code, store.pages, rec.Body.String())
				}
			})
		}
	}
}
