package oci

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func serveTestV2(d *Driver, rt spi.Runtime, repo domain.Repository, method, target string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/v2/"+repo.Name+"/"+target, body)
	w := httptest.NewRecorder()
	d.ServeV2(w, r, spi.ProtocolRequest{
		Repository: repo, RelPath: strings.TrimPrefix(r.URL.Path, "/v2/"+repo.Name+"/"),
		Principal: domain.Principal{Authenticated: true},
	}, false, rt)
	return w
}

func TestManifestSizeLimitPreservesExistingTag(t *testing.T) {
	d, rt := New(), newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	target := "team/app/manifests/latest"
	raw := []byte(`{"schemaVersion":2}`)
	exact := append(bytes.Clone(raw), bytes.Repeat([]byte(" "), maxManifestBytes-len(raw))...)
	if w := serveTestV2(d, rt, repo, http.MethodPut, target, bytes.NewReader(exact)); w.Code != http.StatusCreated {
		t.Fatalf("PUT at limit: %d %s", w.Code, w.Body)
	}
	oversized := append(bytes.Clone(exact), ' ')
	r := httptest.NewRequest(http.MethodPut, "/v2/hosted/"+target, bytes.NewReader(oversized))
	r.ContentLength = -1
	w := httptest.NewRecorder()
	d.ServeV2(w, r, spi.ProtocolRequest{Repository: repo, RelPath: target, Principal: domain.Principal{Authenticated: true}}, false, rt)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"code":"MANIFEST_INVALID"`) {
		t.Fatalf("oversized PUT: %d %s", w.Code, w.Body)
	}
	_, err := d.ImportAsset(t.Context(), rt, repo, "v2/"+target, "", bytes.NewReader(oversized), "")
	if de, ok := domain.AsError(err); !ok || de.Status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized migration: %v", err)
	}
	if w := serveTestV2(d, rt, repo, http.MethodGet, target, nil); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), exact) {
		t.Fatalf("original tag changed: %d (%d bytes)", w.Code, w.Body.Len())
	}
	if count := len(rt.assets[repo.ID]); count != 2 {
		t.Fatalf("oversized writes created new assets: %d", count)
	}
}

func TestRetentionKeepsIndependentNamedManifestAndReclaimsTagAliases(t *testing.T) {
	d, rt := New(), newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const image = "team/app"
	importAsset := func(key, data string) {
		t.Helper()
		if _, err := d.ImportAsset(t.Context(), rt, repo, key, "", strings.NewReader(data), sha256Hex([]byte(data))); err != nil {
			t.Fatal(err)
		}
	}
	blob := func(data string) string {
		digest := "sha256:" + sha256Hex([]byte(data))
		importAsset("v2/"+image+"/blobs/"+digest, data)
		return digest
	}
	config, shared, independent, obsolete := blob("config"), blob("shared"), blob("independent"), blob("obsolete")
	manifest := func(layers ...string) string {
		layerDescriptors := make([]string, 0, len(layers))
		for _, layer := range layers {
			layerDescriptors = append(layerDescriptors, fmt.Sprintf(`{"digest":%q}`, layer))
		}
		return fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":%q},"layers":[%s]}`, config, strings.Join(layerDescriptors, ","))
	}
	standalone, tagged := manifest(shared, independent), manifest(shared, obsolete)
	standaloneRef, taggedRef := "sha256:"+sha256Hex([]byte(standalone)), "sha256:"+sha256Hex([]byte(tagged))
	importAsset("v2/"+image+"/manifests/pinned-tag", standalone)
	if w := serveTestV2(d, rt, repo, http.MethodGet, image+"/manifests/"+standaloneRef, nil); w.Code != http.StatusOK ||
		w.Body.String() != standalone || w.Header().Get("Content-Type") != "application/vnd.oci.image.manifest.v1+json" {
		t.Fatalf("tag alias GET: %d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	importAsset("v2/"+image+"/manifests/"+standaloneRef, standalone)
	importAsset("v2/"+image+"/manifests/obsolete-tag", tagged)
	if w := serveTestV2(d, rt, repo, http.MethodPut, "other/app/manifests/obsolete", strings.NewReader(tagged)); w.Code != http.StatusCreated {
		t.Fatalf("hosted tag PUT: %d %s", w.Code, w.Body)
	}

	// Model an existing named digest with no provenance and an index that pins it.
	legacyChild := manifest(independent)
	childRef := "sha256:" + sha256Hex([]byte(legacyChild))
	childPath := namedManifestPrefix + "legacy/app/" + childRef
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: childPath, Body: strings.NewReader(legacyChild)}); err != nil {
		t.Fatal(err)
	}
	index := fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":%q}]}`, childRef)
	indexRef := "sha256:" + sha256Hex([]byte(index))
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
		Repository: repo, RelPath: namedManifestPrefix + "legacy/app/" + indexRef, Body: strings.NewReader(index),
	}); err != nil {
		t.Fatal(err)
	}

	assets, err := rt.ListAssets(t.Context(), repo.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := d.PlanRetention(t.Context(), spi.RetentionInput{
		Repository: repo, Assets: assets,
		Eligible: func(domain.Asset) bool { return true },
		Open: func(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
			_, r, err := rt.GetAsset(ctx, repo, a.Path)
			return r, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range plan.Delete {
		if err := rt.DeleteAsset(t.Context(), repo, row.Path); err != nil {
			t.Fatal(err)
		}
	}
	if plan.Summary.ProtectedSharedLayers != 2 {
		t.Fatalf("protected layer count: %+v", plan.Summary)
	}
	for _, path := range []string{
		"manifests/tags/team/app/pinned-tag", "manifests/tags/team/app/obsolete-tag",
		namedManifestPrefix + image + "/" + taggedRef, globalManifestPrefix + strings.TrimPrefix(taggedRef, "sha256:"),
	} {
		if _, err := rt.HeadAsset(t.Context(), repo, path); !domain.IsCode(err, domain.ErrCodeNotFound) {
			t.Errorf("tag alias not removed: %s (%v)", path, err)
		}
	}
	for path, want := range map[string]string{
		image + "/manifests/" + standaloneRef: standalone, "legacy/app/manifests/" + indexRef: index,
		"legacy/app/manifests/" + childRef: legacyChild, image + "/blobs/" + config: "config",
		image + "/blobs/" + shared: "shared", image + "/blobs/" + independent: "independent",
	} {
		if w := serveTestV2(d, rt, repo, http.MethodGet, path, nil); w.Code != http.StatusOK || w.Body.String() != want {
			t.Errorf("protected GET %s: %d %q", path, w.Code, w.Body)
		}
	}
	if w := serveTestV2(d, rt, repo, http.MethodGet, image+"/blobs/"+obsolete, nil); w.Code != http.StatusNotFound {
		t.Errorf("unreferenced layer GET: %d %s", w.Code, w.Body)
	}
}
