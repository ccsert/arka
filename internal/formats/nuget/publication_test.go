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
	mu                    sync.Mutex
	failPackageWrite      bool
	attemptedSecondWrite  bool
	failSpecDelete        bool
	attemptedSecondDelete bool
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

func (r *transactionalNuGetRuntime) DeleteAsset(ctx context.Context, repo domain.Repository, path string) error {
	staged, ok := ctx.Value(nugetPublicationKey{}).(*testRuntime)
	if !ok {
		return domain.InvalidState("NuGet asset deletion outside publication")
	}
	if r.failSpecDelete && strings.HasSuffix(path, ".nuspec") {
		_, err := staged.HeadAsset(ctx, repo, flatPackagePath("arka.demo", "1.0.0"))
		r.attemptedSecondDelete = domain.IsCode(err, domain.ErrCodeNotFound)
		return domain.StorageError("delete nuspec", io.ErrClosedPipe)
	}
	return staged.DeleteAsset(ctx, repo, path)
}

func TestNuGetDeleteRollbackLeavesBothAssetsVisible(t *testing.T) {
	d := New()
	rt := &transactionalNuGetRuntime{testRuntime: newRuntime(), failSpecDelete: true}
	host := repository("host", domain.RepoTypeHosted)
	data := nupkg(t, "Arka.Demo", "1.0.0")
	request(t, d, rt, host, http.MethodPut, publishPath, data, nil, http.StatusCreated)
	const deletePath = publishPath + "/Arka.Demo/1.0.0"
	spec := flatNuspecPath("arka.demo", "1.0.0")
	pkg := flatPackagePath("arka.demo", "1.0.0")

	request(t, d, rt, host, http.MethodDelete, deletePath, nil, nil, http.StatusServiceUnavailable)
	if !rt.attemptedSecondDelete {
		t.Fatal("nuspec deletion did not fail after staging nupkg deletion")
	}
	request(t, d, rt, host, http.MethodGet, spec, nil, nil, http.StatusOK)
	request(t, d, rt, host, http.MethodGet, pkg, nil, nil, http.StatusOK)

	rt.failSpecDelete = false
	request(t, d, rt, host, http.MethodDelete, deletePath, nil, nil, http.StatusNoContent)
	request(t, d, rt, host, http.MethodGet, spec, nil, nil, http.StatusNotFound)
	request(t, d, rt, host, http.MethodGet, pkg, nil, nil, http.StatusNotFound)
	request(t, d, rt, host, http.MethodDelete, deletePath, nil, nil, http.StatusNotFound)
}

func TestNuGetDeleteAndRepublishKeepCompanionsTogether(t *testing.T) {
	d := New()
	rt := &transactionalNuGetRuntime{testRuntime: newRuntime()}
	host := repository("host", domain.RepoTypeHosted)
	data := nupkg(t, "Arka.Demo", "1.0.0")
	request(t, d, rt, host, http.MethodPut, publishPath, data, nil, http.StatusCreated)

	start := make(chan struct{})
	published := make(chan *httptest.ResponseRecorder, 1)
	deleted := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		<-start
		published <- pushNuGet(d, rt, host, data)
	}()
	go func() {
		<-start
		w := httptest.NewRecorder()
		p := publishPath + "/Arka.Demo/1.0.0"
		r := httptest.NewRequest(http.MethodDelete, "/repository/nuget/"+p, nil)
		d.Serve(w, r, spi.ProtocolRequest{Repository: host, RelPath: p}, rt)
		deleted <- w
	}()
	close(start)
	pub, del := <-published, <-deleted
	if pub.Code != http.StatusCreated || del.Code != http.StatusNoContent {
		t.Fatalf("publish returned %d %s, delete returned %d %s", pub.Code, pub.Body.String(), del.Code, del.Body.String())
	}

	pkg, pkgErr := rt.HeadAsset(t.Context(), host, flatPackagePath("arka.demo", "1.0.0"))
	spec, specErr := rt.HeadAsset(t.Context(), host, flatNuspecPath("arka.demo", "1.0.0"))
	if domain.IsCode(pkgErr, domain.ErrCodeNotFound) && domain.IsCode(specErr, domain.ErrCodeNotFound) {
		return
	}
	if pkgErr != nil || specErr != nil || pkg.SizeBytes != int64(len(data)) || spec.SizeBytes != int64(len(nuspec("Arka.Demo", "1.0.0"))) {
		t.Fatalf("archive and nuspec must both be present or both absent, archive %v, spec %v", pkgErr, specErr)
	}
}
