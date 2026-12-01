package conan

import (
	"context"
	"encoding/json"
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

func TestHostedSearchRevisionsAndFilesPaginateVisibleAssets(t *testing.T) {
	const revisions = "conans/alpha/1.0/_/_/revisions/"
	const files = revisions + "r1/files"
	const search = "v2/conans/search"
	s := &paginationStore{repo: domain.Repository{ID: domain.NewRepoID(), Format: "conan", Type: domain.RepoTypeHosted, Online: true}}
	for i := range 10000 {
		s.paths = append(s.paths, fmt.Sprintf("%s/a-extra-%05d", files, i))
	}
	s.paths = append(s.paths,
		files+"/z-visible", files+"/zz-private", revisions+"r2/files/conanfile.py", revisions+"r3/files/conanfile.py",
		"conans/bravo/1.0/_/_/revisions/r1/files/conanfile.py", "conans/charlie/1.0/_/_/revisions/r1/files/conanfile.py")
	for _, p := range []string{search, "v2/" + strings.TrimSuffix(revisions, "/"), "v2/" + files, files + "/a-extra-*",
		files + "/z-visible", revisions + "r2/", "conans/bravo/"} {
		// The exact list routes must grant entry without also granting all descendants.
		id := domain.NewSelectorID()
		expression := fmt.Sprintf("path == %q", "/"+p)
		if prefix, ok := strings.CutSuffix(p, "*"); ok {
			expression = fmt.Sprintf("path =^ %q", "/"+prefix)
		} else if strings.HasSuffix(p, "/") {
			expression = fmt.Sprintf("path =^ %q", "/"+p)
		}
		s.grants = append(s.grants, domain.Grant{Permission: domain.PermRead, SelectorID: &id, SelectorExpression: expression})
	}
	d := New()
	var refs searchResponse
	body := paginationRequest(t, d, s, search).Body.Bytes()
	if err := json.Unmarshal(body, &refs); err != nil || !slices.Equal(refs.Results, []string{"alpha/1.0@_/_", "bravo/1.0@_/_"}) {
		t.Fatalf("unexpected search results (%v): %s", err, body)
	}
	var revs revisionsResponse
	body = paginationRequest(t, d, s, "v2/"+strings.TrimSuffix(revisions, "/")).Body.Bytes()
	if err := json.Unmarshal(body, &revs); err != nil || len(revs.Revisions) != 2 || revs.Revisions[0].Revision != "r1" || revs.Revisions[1].Revision != "r2" {
		t.Fatalf("unexpected revisions (%v): %s", err, body)
	}
	var listed filesListResponse
	body = paginationRequest(t, d, s, "v2/"+files).Body.Bytes()
	if err := json.Unmarshal(body, &listed); err != nil || len(listed.Files) != 10001 {
		t.Fatalf("unexpected file count %d (%v)", len(listed.Files), err)
	}
	_, visible := listed.Files["z-visible"]
	_, private := listed.Files["zz-private"]
	if !visible || private {
		t.Fatalf("visible=%t private=%t", visible, private)
	}
}
