package maven

import (
	"context"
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
	repo   domain.Repository
	paths  []string
	grants []domain.Grant
	pages  int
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
