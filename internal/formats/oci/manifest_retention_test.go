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
	if w := serveTestV2(d, rt, repo, http.MethodPut, image+"/manifests/obsolete-tag", strings.NewReader(tagged)); w.Code != http.StatusCreated {
		t.Fatalf("hosted tag PUT: %d %s", w.Code, w.Body)
	}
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
		tagAliasPath(image, strings.TrimPrefix(taggedRef, "sha256:")), tagAliasPath("other/app", strings.TrimPrefix(taggedRef, "sha256:")),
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

func TestMigrationDigestPathPreservesExistingInventory(t *testing.T) {
	d, rt := New(), newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	raw := `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	oldPath := "manifests/digests/team/app/sha256:" + digest
	legacy, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: oldPath, Body: strings.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"v2/team/app/manifests/sha256:" + digest, oldPath} {
		plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: path, SHA256: digest})
		if err != nil || plan.TargetPath != oldPath {
			t.Fatalf("plan for %q: %+v, %v", path, plan, err)
		}
		stored, err := rt.HeadAsset(t.Context(), repo, plan.TargetPath)
		if err != nil || stored.ID != legacy.ID || stored.SHA256 != digest || stored.SizeBytes != int64(len(raw)) {
			t.Fatalf("old inventory checksum evidence for %q: %+v, %v", path, stored, err)
		}
	}
}

func TestRetentionSweepsOrphanAliasesAndFollowsNestedIndexes(t *testing.T) {
	d, rt := New(), newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const image = "team/app"
	store := func(path, body string) string {
		t.Helper()
		a, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader(body)})
		if err != nil {
			t.Fatal(err)
		}
		return a.SHA256
	}
	blob := func(data string) string {
		digest := sha256Hex([]byte(data))
		store("blobs/"+digest, data)
		return digest
	}
	push := func(tag, body string) string {
		t.Helper()
		w := serveTestV2(d, rt, repo, http.MethodPut, image+"/manifests/"+tag, strings.NewReader(body))
		if w.Code != http.StatusCreated {
			t.Fatalf("PUT %s: %d %s", tag, w.Code, w.Body)
		}
		return strings.TrimPrefix(w.Header().Get("Docker-Content-Digest"), "sha256:")
	}
	manifest := func(config, layer string) string {
		return fmt.Sprintf(`{"schemaVersion":2,"config":{"digest":"sha256:%s"},"layers":[{"digest":"sha256:%s"}]}`, config, layer)
	}
	index := func(child string) string {
		return fmt.Sprintf(`{"schemaVersion":2,"manifests":[{"digest":"sha256:%s"}]}`, child)
	}
	config, layer := blob("old config"), blob("old layer")
	old := push("moving", manifest(config, layer))
	childLayer := blob("nested layer")
	child := push("child", manifest(config, childLayer))
	inner := push("inner", index(child))
	push("moving", index(inner))
	for _, tag := range []string{"child", "inner"} {
		w := serveTestV2(d, rt, repo, http.MethodDelete, image+"/manifests/"+tag, nil)
		if w.Code != http.StatusAccepted {
			t.Fatalf("DELETE %s: %d %s", tag, w.Code, w.Body)
		}
	}
	legacyConfig, legacyLayer := blob("legacy config"), blob("legacy layer")
	legacy := manifest(legacyConfig, legacyLayer)
	legacyDigest := sha256Hex([]byte(legacy))
	store(globalManifestPrefix+legacyDigest, legacy)
	store(tagManifestPrefix+image+"/legacy", legacy)
	legacyNamedLayer := blob("legacy named layer")
	named := manifest(legacyConfig, legacyNamedLayer)
	namedDigest := sha256Hex([]byte(named))
	store(namedManifestDigestPath(image, namedDigest), named)
	store(tagManifestPrefix+image+"/legacy-named", named)

	assets, _ := rt.ListAssets(t.Context(), repo.ID, "", 0)
	plan, err := d.PlanRetention(t.Context(), spi.RetentionInput{
		Repository: repo, Assets: assets, Eligible: func(a domain.Asset) bool {
			return a.Path != tagManifestPrefix+image+"/moving"
		}, Open: func(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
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
	for target, status := range map[string]int{
		"manifests/sha256:" + old: http.StatusNotFound, "blobs/sha256:" + layer: http.StatusNotFound,
		"manifests/sha256:" + inner: http.StatusOK, "manifests/sha256:" + child: http.StatusOK,
		"blobs/sha256:" + childLayer: http.StatusOK, "blobs/sha256:" + config: http.StatusOK,
		"manifests/legacy": http.StatusNotFound, "manifests/legacy-named": http.StatusNotFound,
		"manifests/sha256:" + legacyDigest: http.StatusOK, "manifests/sha256:" + namedDigest: http.StatusOK,
		"blobs/sha256:" + legacyConfig: http.StatusOK, "blobs/sha256:" + legacyLayer: http.StatusOK,
		"blobs/sha256:" + legacyNamedLayer: http.StatusOK,
	} {
		w := serveTestV2(d, rt, repo, http.MethodGet, image+"/"+target, nil)
		if w.Code != status {
			t.Errorf("GET %s: got %d, want %d (%s)", target, w.Code, status, w.Body)
		}
	}
}

func TestMigratedTagRetentionSeparatesIndependentDigest(t *testing.T) {
	for _, independent := range []bool{false, true} {
		t.Run(fmt.Sprint(independent), func(t *testing.T) {
			d, rt := New(), newMockRuntime()
			repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
			const image, layer = "team/app", "unique layer"
			layerDigest := sha256Hex([]byte(layer))
			raw := fmt.Sprintf(`{"schemaVersion":2,"layers":[{"digest":"sha256:%s"}]}`, layerDigest)
			digest := sha256Hex([]byte(raw))
			migrate := func(path, raw string) domain.Asset {
				t.Helper()
				a, err := d.ImportAsset(t.Context(), rt, repo, path, "", strings.NewReader(raw), "")
				if err != nil {
					t.Fatal(err)
				}
				return a
			}
			migrate("v2/"+image+"/blobs/sha256:"+layerDigest, layer)
			var pinned domain.Asset
			if independent {
				pinned = migrate("v2/"+image+"/manifests/sha256:"+digest, raw)
			}
			tag := migrate("v2/"+image+"/manifests/latest", raw)
			if _, err := rt.HeadAsset(t.Context(), repo, tagAliasPath(image, digest)); err != nil {
				t.Fatal(err)
			}
			got, err := rt.HeadAsset(t.Context(), repo, namedManifestDigestPath(image, digest))
			if independent && (err != nil || got.ID != pinned.ID) || !independent && !domain.IsCode(err, domain.ErrCodeNotFound) {
				t.Fatalf("independent digest changed: %+v, %v", got, err)
			}
			if err := rt.DeleteAsset(t.Context(), repo, tag.Path); err != nil {
				t.Fatal(err)
			}
			deleted := plannedRetentionPaths(t, rt, repo)
			for _, path := range []string{tagAliasPath(image, digest), "blobs/" + layerDigest} {
				if deleted[path] == independent {
					t.Errorf("retention plan for %q: %v", path, deleted)
				}
			}
			if deleted[pinned.Path] {
				t.Fatal("independent digest selected for deletion")
			}
		})
	}
}

func TestRetentionPrunesOnlyUnreachableImageAliasOfSharedDigest(t *testing.T) {
	d, rt := New(), newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const raw = `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	for _, image := range []string{"team/retained", "team/retired"} {
		if w := serveTestV2(d, rt, repo, http.MethodPut, image+"/manifests/latest", strings.NewReader(raw)); w.Code != http.StatusCreated {
			t.Fatalf("PUT %s: %d %s", image, w.Code, w.Body)
		}
	}
	if w := serveTestV2(d, rt, repo, http.MethodDelete, "team/retired/manifests/latest", nil); w.Code != http.StatusAccepted {
		t.Fatalf("DELETE retired tag: %d %s", w.Code, w.Body)
	}
	assets, err := rt.ListAssets(t.Context(), repo.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := d.PlanRetention(t.Context(), spi.RetentionInput{
		Repository: repo, Assets: assets, KeepLastVersions: 1,
		Eligible: func(domain.Asset) bool { return true },
		Open: func(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
			_, r, err := rt.GetAsset(ctx, repo, a.Path)
			return r, err
		},
	})
	if err != nil || len(plan.Delete) != 1 || plan.Delete[0].Path != tagAliasPath("team/retired", digest) {
		t.Fatalf("retention of shared digest: %+v, %v", plan.Delete, err)
	}
}

func plannedRetentionPaths(t *testing.T, rt *mockRuntime, repo domain.Repository) map[string]bool {
	t.Helper()
	assets, err := rt.ListAssets(t.Context(), repo.ID, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := New().PlanRetention(t.Context(), spi.RetentionInput{
		Repository: repo, Assets: assets, Eligible: func(domain.Asset) bool { return true },
		Open: func(ctx context.Context, a domain.Asset) (io.ReadCloser, error) {
			_, body, err := rt.GetAsset(ctx, repo, a.Path)
			return body, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	deleted := make(map[string]bool)
	for _, a := range plan.Delete {
		deleted[a.Path] = true
	}
	return deleted
}
