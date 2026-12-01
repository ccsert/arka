package cargo

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const historicalIndex = `{"name":"demo","vers":"1.0.0","cksum":"abcd","yanked":false,"future-field":{"value":42}}` + "\n"
const demoIndexPath = "index/de/mo/demo"

func cargoRequest(d *Driver, rt spi.Runtime, repo domain.Repository, method, path string, body []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/repository/cargo/"+path, bytes.NewReader(body))
	d.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: path}, rt)
	return w
}

func seedCargoIndex(t *testing.T, rt spi.Runtime, repo domain.Repository, raw string) {
	t.Helper()
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
		Repository: repo, RelPath: demoIndexPath, Body: strings.NewReader(raw),
	}); err != nil {
		t.Fatal(err)
	}
}

func assertSpoolEmpty(t *testing.T, dir string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("publish spool files remain: %v (%v)", files, err)
	}
}

func TestInvalidCargoIndexRejectsPublishYankAndUnyank(t *testing.T) {
	for _, failure := range []string{"bad line", "malformed entry", "wrong crate", "missing checksum", "duplicate version", "line limit", "index limit", "read failure"} {
		t.Run(failure, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TMPDIR", dir)
			raw := historicalIndex
			switch failure {
			case "bad line":
				raw += "{broken}\n"
			case "malformed entry":
				raw += `{"name":"demo"}` + "\n"
			case "wrong crate":
				raw += strings.ReplaceAll(strings.ReplaceAll(historicalIndex, "demo", "other"), "1.0.0", "3.0.0")
			case "missing checksum":
				raw += strings.ReplaceAll(strings.ReplaceAll(historicalIndex, `"cksum":"abcd",`, ""), "1.0.0", "3.0.0")
			case "duplicate version":
				raw += historicalIndex
			case "line limit":
				raw += strings.Repeat(" ", maxSparseIndexLineBytes+1) + "\n"
			case "index limit":
				raw = strings.Repeat(historicalIndex, maxSparseIndexBytes/len(historicalIndex)+1)
			}
			rt := newMockRuntime()
			d := New()
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
			seedCargoIndex(t, rt, repo, raw)
			var active spi.Runtime = rt
			status := http.StatusInternalServerError
			if failure == "read failure" {
				active = cargoIndexReadFailure{rt}
				status = http.StatusServiceUnavailable
			}
			frame := buildPublishFrame(t, publishMetadata{Name: "demo", Vers: "2.0.0"}, []byte("crate"))
			if w := cargoRequest(d, active, repo, http.MethodPut, "api/v1/crates/new", frame); w.Code != status {
				t.Fatalf("publish returned %d: %s", w.Code, w.Body.String())
			}
			if w := cargoRequest(d, active, repo, http.MethodDelete, "api/v1/crates/demo/1.0.0/yank", nil); w.Code != status {
				t.Fatalf("yank returned %d: %s", w.Code, w.Body.String())
			}
			if w := cargoRequest(d, active, repo, http.MethodPut, "api/v1/crates/demo/1.0.0/unyank", nil); w.Code != status {
				t.Fatalf("unyank returned %d: %s", w.Code, w.Body.String())
			}
			if current := rt.assets[repo.ID][demoIndexPath].data; string(current) != raw {
				t.Fatal("stored index bytes changed")
			}
			if _, err := rt.HeadAsset(t.Context(), repo, "crates/demo/2.0.0/demo-2.0.0.crate"); !domain.IsCode(err, domain.ErrCodeNotFound) {
				t.Fatalf("failed publish exposed new crate: %v", err)
			}
			assertSpoolEmpty(t, dir)
		})
	}
}

type cargoIndexReadFailure struct{ *mockRuntime }

func (r cargoIndexReadFailure) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	asset, reader, err := r.mockRuntime.GetAsset(ctx, repo, path)
	if err != nil || path != demoIndexPath {
		return asset, reader, err
	}
	reader.Close()
	return asset, io.NopCloser(io.MultiReader(strings.NewReader(historicalIndex), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
}

type cargoPublicationKey struct{}

type lockedCargoRuntime struct {
	*mockRuntime
	lock sync.Mutex
}

func (r *lockedCargoRuntime) WithRepositoryAssetLock(ctx context.Context, repo domain.RepoID, key string, write func(context.Context) error) error {
	if key != demoIndexPath {
		return domain.InvalidState("Cargo publication and yank must lock the sparse index")
	}
	r.lock.Lock()
	defer r.lock.Unlock()
	return write(context.WithValue(ctx, cargoPublicationKey{}, repo))
}

func (r *lockedCargoRuntime) GetAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, io.ReadCloser, error) {
	if ctx.Value(cargoPublicationKey{}) != repo.ID {
		return domain.Asset{}, nil, domain.InvalidState("Cargo index read outside publication")
	}
	return r.mockRuntime.GetAsset(ctx, repo, path)
}

func (r *lockedCargoRuntime) PutAsset(ctx context.Context, req spi.PutAssetRequest) (domain.Asset, error) {
	if ctx.Value(cargoPublicationKey{}) != req.Repository.ID {
		return domain.Asset{}, domain.InvalidState("Cargo write outside publication")
	}
	return r.mockRuntime.PutAsset(ctx, req)
}

func TestConcurrentCargoPublishAndYank(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	rt := &lockedCargoRuntime{mockRuntime: newMockRuntime()}
	d := New()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	seedCargoIndex(t, rt.mockRuntime, repo, historicalIndex)
	frame := buildPublishFrame(t, publishMetadata{Name: "demo", Vers: "2.0.0"}, []byte("crate"))
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	go func() {
		<-start
		results <- cargoRequest(d, rt, repo, http.MethodPut, "api/v1/crates/new", frame)
	}()
	go func() {
		<-start
		results <- cargoRequest(d, rt, repo, http.MethodDelete, "api/v1/crates/demo/1.0.0/yank", nil)
	}()
	close(start)
	for range 2 {
		if w := <-results; w.Code != http.StatusOK {
			t.Errorf("mutation returned %d: %s", w.Code, w.Body.String())
		}
	}
	raw := rt.assets[repo.ID][demoIndexPath].data
	entries, err := parseIndexEntries(raw, "demo")
	if err != nil || len(entries) != 2 || entries[0].Vers != "1.0.0" || !entries[0].Yanked ||
		entries[1].Vers != "2.0.0" || entries[1].Yanked || !bytes.Contains(raw, []byte(`"future-field":{"value":42}`)) {
		t.Fatalf("concurrent writes lost index data: %s (%v)", raw, err)
	}
	assertSpoolEmpty(t, dir)
}

func TestCargoTruncatedPublishCleansSpool(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	frame := buildPublishFrame(t, publishMetadata{Name: "demo", Vers: "2.0.0"}, []byte("a"))
	metaLen := binary.LittleEndian.Uint32(frame)
	binary.LittleEndian.PutUint32(frame[4+metaLen:], maxCrateLen)
	if w := cargoRequest(New(), rt, repo, http.MethodPut, "api/v1/crates/new", frame); w.Code != http.StatusBadRequest {
		t.Fatalf("truncated publish returned %d: %s", w.Code, w.Body.String())
	}
	if len(rt.assets[repo.ID]) != 0 {
		t.Fatal("truncated publish wrote assets")
	}
	assertSpoolEmpty(t, dir)
}
