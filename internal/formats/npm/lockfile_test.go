package npm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Opt-in native acceptance: freeze lockfiles against a prior registry, switch the
// same endpoint to a cold Arka proxy, and verify identical installs and lock bytes.
func TestNativeScopedFrozenLockfiles(t *testing.T) {
	if os.Getenv("ARKA_TEST_NPM_LOCKFILES") != "1" {
		t.Skip("set ARKA_TEST_NPM_LOCKFILES=1 for native npm and pnpm acceptance")
	}
	const manifest = `{"name":"@acme/widget","version":"1.0.0"}`
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "package/package.json", Mode: 0644, Size: int64(len(manifest))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum512(archive.Bytes())
	integrity := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
	const pkg = "@acme/widget"
	const localArchive = pkg + "/-/widget-1.0.0.tgz"
	metadata := func(w http.ResponseWriter, tarball string) {
		fmt.Fprintf(w, `{"name":"@acme/widget","dist-tags":{"latest":"1.0.0"},"versions":{"1.0.0":{"name":"@acme/widget","version":"1.0.0","dist":{"integrity":%q,"tarball":%q}}}}`, integrity, tarball)
	}
	for _, pm := range []string{"npm", "pnpm"} {
		t.Run(pm, func(t *testing.T) {
			var fetched atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/meta/@acme/widget":
					metadata(w, "/download/deep/object%2Fartifact?sig=1%2B2")
				case "/download/deep/object/artifact":
					if r.URL.RawQuery != "sig=1%2B2" {
						t.Error("signed URL changed")
					}
					fetched.Add(1)
					w.Write(archive.Bytes())
				default:
					http.NotFound(w, r)
				}
			}))
			defer origin.Close()
			var cutover atomic.Bool
			repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy, Name: "npm", Upstream: &domain.UpstreamConfig{URL: origin.URL + "/meta"}}
			rt := &networkRuntime{newMockRuntime(), core.NewKernel(core.KernelOptions{})}
			defer rt.network.Shutdown(context.Background())
			d := New()
			var gateway *httptest.Server
			gateway = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				p := strings.TrimPrefix(r.URL.Path, "/repository/npm/")
				if cutover.Load() {
					d.Serve(w, r, spi.ProtocolRequest{Repository: repo, RelPath: p, BaseURL: gateway.URL}, rt)
					return
				}
				if p == pkg {
					metadata(w, gateway.URL+"/repository/npm/"+localArchive)
					return
				}
				if p == localArchive {
					w.Write(archive.Bytes())
					return
				}
				http.NotFound(w, r)
			}))
			defer gateway.Close()
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"consumer","version":"1.0.0","dependencies":{"@acme/widget":"1.0.0"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".npmrc"), []byte("registry="+gateway.URL+"/repository/npm/\naudit=false\nfund=false\n"), 0600); err != nil {
				t.Fatal(err)
			}
			run := func(args ...string) {
				t.Helper()
				cmd := exec.Command(pm, args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "CI=true", "NPM_CONFIG_CACHE="+t.TempDir(), "NPM_CONFIG_USERCONFIG="+filepath.Join(dir, ".npmrc"), "COREPACK_ENABLE_PROJECT_SPEC=0")
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s %v: %v\n%s", pm, args, err, out)
				}
			}
			lock := "package-lock.json"
			if pm == "npm" {
				run("install", "--package-lock-only", "--ignore-scripts")
			} else {
				lock = "pnpm-lock.yaml"
				run("install", "--lockfile-only", "--ignore-scripts", "--store-dir", t.TempDir())
			}
			file := filepath.Join(dir, lock)
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			cutover.Store(true)
			if pm == "npm" {
				run("ci", "--ignore-scripts")
			} else {
				run("install", "--frozen-lockfile", "--ignore-scripts", "--store-dir", t.TempDir())
			}
			after, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("lockfile changed", err)
			}
			installed, err := os.ReadFile(filepath.Join(dir, "node_modules", "@acme", "widget", "package.json"))
			if err != nil || string(installed) != manifest || fetched.Load() != 1 {
				t.Fatal(string(installed), err, fetched.Load())
			}
		})
	}
}
