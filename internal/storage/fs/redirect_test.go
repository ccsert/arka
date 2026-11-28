package fs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/spi"
)

func TestInternalRedirect(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	for _, prefix := range []string{"", "/", "//alias", "/alias/../outside", "/alias/%2e%2e", "/alias\r\nX-Foo: bar", "/alias?x=1", "/a\\b", "/.tmp"} {
		cfg, _ := json.Marshal(Config{RootDir: base, FSAccelEnabled: true, FSAccelPrefix: prefix})
		if _, err := Factory(ctx, cfg); err == nil {
			t.Errorf("accepted unsafe redirect prefix %q", prefix)
		}
	}
	cfg, _ := json.Marshal(Config{RootDir: base, FSAccelEnabled: true, FSAccelPrefix: "/internal-blobs/"})
	store, err := Factory(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Put(ctx, strings.NewReader("filesystem-offload"))
	if err != nil {
		t.Fatal(err)
	}
	redirect := store.(spi.InternalRedirectBlobStore)
	want := "/internal-blobs/" + d.SHA256[:2] + "/" + d.SHA256[2:4] + "/" + d.SHA256
	if key, value, ok := redirect.InternalRedirect(d.SHA256); !ok || key != "X-Accel-Redirect" || value != want {
		t.Fatalf("got %q %q %t", key, value, ok)
	}
	for _, bad := range []string{"../outside", "%2e%2e", d.SHA256 + "\r\nInjected: value", strings.Repeat("a", 64)} {
		if _, _, ok := redirect.InternalRedirect(bad); ok {
			t.Errorf("redirected an invalid or absent digest %q", bad)
		}
	}
	cfg, _ = json.Marshal(Config{RootDir: base, FSAccelEnabled: true, FSAccelHeader: "X-Sendfile"})
	store, err = Factory(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(base)
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(real, d.SHA256[:2], d.SHA256[2:4], d.SHA256)
	if key, value, ok := store.(spi.InternalRedirectBlobStore).InternalRedirect(d.SHA256); !ok || key != "X-Sendfile" || value != filename {
		t.Fatalf("got %q %q %t", key, value, ok)
	}
	if err := os.Remove(filename); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filename); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := redirect.InternalRedirect(d.SHA256); ok {
		t.Fatal("offload followed a symlink outside the blob store")
	}
}
