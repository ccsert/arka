package nuget

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type nugetPublicationKey struct{}

type transactionalNuGetRuntime struct {
	*testRuntime
	mu                   sync.Mutex
	failPackageWrite     bool
	attemptedSecondWrite bool
}

func (r *transactionalNuGetRuntime) WithRepositoryAssetLock(ctx context.Context, repo domain.RepoID, key string, write func(context.Context) error) error {
	if key != flatPackagePath("arka.demo", "1.0.0") {
		return domain.InvalidState("unexpected NuGet publication key")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	staged := newRuntime()
	staged.assets[repo] = maps.Clone(r.assets[repo])
	if err := write(context.WithValue(ctx, nugetPublicationKey{}, staged)); err != nil {
		return err
	}
	r.assets[repo] = staged.assets[repo]
	return nil
}

func (r *transactionalNuGetRuntime) HeadAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, error) {
	if staged, ok := ctx.Value(nugetPublicationKey{}).(*testRuntime); ok {
		return staged.HeadAsset(ctx, repo, path)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.testRuntime.HeadAsset(ctx, repo, path)
}

func (r *transactionalNuGetRuntime) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	staged, ok := ctx.Value(nugetPublicationKey{}).(*testRuntime)
	if !ok {
		return domain.Asset{}, domain.InvalidState("NuGet asset write outside publication")
	}
	if r.failPackageWrite && strings.HasSuffix(req.RelPath, ".nupkg") {
		_, err := staged.HeadAsset(ctx, req.Repository, flatNuspecPath("arka.demo", "1.0.0"))
		r.attemptedSecondWrite = err == nil
		return domain.Asset{}, domain.StorageError("write nupkg", io.ErrClosedPipe)
	}
	return staged.PutAsset(ctx, req)
}

func pushNuGet(d *Driver, rt spi.Runtime, repo domain.Repository, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPut, "/repository/nuget/"+publishPath, bytes.NewReader(body))
	w := httptest.NewRecorder()
	d.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: publishPath}, rt)
	return w
}

func TestNuGetFailedPackageWriteLeavesNuspecInvisible(t *testing.T) {
	d := New()
	rt := &transactionalNuGetRuntime{testRuntime: newRuntime(), failPackageWrite: true}
	host := repository("host", domain.RepoTypeHosted)
	data := nupkg(t, "Arka.Demo", "1.0.0")
	if w := pushNuGet(d, rt, host, data); w.Code != http.StatusServiceUnavailable || !rt.attemptedSecondWrite {
		t.Fatalf("expected nupkg write to fail after staging nuspec, got %d: %s", w.Code, w.Body.String())
	}
	spec := flatNuspecPath("arka.demo", "1.0.0")
	pkg := flatPackagePath("arka.demo", "1.0.0")
	request(t, d, rt, host, http.MethodGet, spec, nil, nil, http.StatusNotFound)
	request(t, d, rt, host, http.MethodGet, pkg, nil, nil, http.StatusNotFound)
	rt.failPackageWrite = false
	if w := pushNuGet(d, rt, host, data); w.Code != http.StatusCreated {
		t.Fatalf("retry returned %d: %s", w.Code, w.Body.String())
	}
	request(t, d, rt, host, http.MethodGet, spec, nil, nil, http.StatusOK)
	request(t, d, rt, host, http.MethodGet, pkg, nil, nil, http.StatusOK)
}

func TestNuGetConcurrentConflictingPublications(t *testing.T) {
	d := New()
	rt := &transactionalNuGetRuntime{testRuntime: newRuntime()}
	host := repository("host", domain.RepoTypeHosted)
	versions := []string{"1.0.0", "1.0.0+build"}
	archives := [][]byte{nupkg(t, "Arka.Demo", versions[0]), nupkg(t, "Arka.Demo", versions[1])}
	type response struct {
		index int
		w     *httptest.ResponseRecorder
	}
	start := make(chan struct{})
	results := make(chan response, len(archives))
	for i, archive := range archives {
		go func() {
			<-start
			results <- response{i, pushNuGet(d, rt, host, archive)}
		}()
	}
	close(start)
	winner, conflicts := -1, 0
	for range archives {
		result := <-results
		switch result.w.Code {
		case http.StatusCreated:
			winner = result.index
		case http.StatusConflict:
			conflicts++
		default:
			t.Errorf("publish returned %d: %s", result.w.Code, result.w.Body.String())
		}
	}
	if winner == -1 || conflicts != 1 {
		t.Fatalf("expected one winner and one conflict, got winner %d and %d conflicts", winner, conflicts)
	}
	spec := request(t, d, rt, host, http.MethodGet, flatNuspecPath("arka.demo", "1.0.0"), nil, nil, http.StatusOK)
	pkg := request(t, d, rt, host, http.MethodGet, flatPackagePath("arka.demo", "1.0.0"), nil, nil, http.StatusOK)
	if spec.Body.String() != nuspec("Arka.Demo", versions[winner]) || !bytes.Equal(pkg.Body.Bytes(), archives[winner]) {
		t.Fatal("stored nuspec and nupkg do not both belong to the winning publication")
	}
}
