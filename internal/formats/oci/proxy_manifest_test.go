package oci

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type restrictedManifestRuntime struct {
	*mockRuntime
	deniedPath string
}

func (rt *restrictedManifestRuntime) HeadAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, error) {
	if path == rt.deniedPath {
		return domain.Asset{}, domain.Forbidden("tag-only permission")
	}
	return rt.mockRuntime.HeadAsset(ctx, repo, path)
}

func TestProxyTagCacheCannotOverwriteHistoricalGlobalDigest(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	const image, layer = "team/app", "original layer"
	layerDigest := sha256Hex([]byte(layer))
	raw := fmt.Sprintf(`{"schemaVersion":2,"layers":[{"digest":"sha256:%s"}]}`, layerDigest)
	digest := sha256Hex([]byte(raw))
	globalPath := globalManifestPrefix + digest
	old, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: globalPath, ContentType: defaultManifestContentType, Body: strings.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{"blobs/" + layerDigest: layer, tagManifestPrefix + image + "/latest": raw} {
		if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: path, Body: strings.NewReader(body)}); err != nil {
			t.Fatal(err)
		}
	}
	w := serveTestV2(New(), &restrictedManifestRuntime{rt, globalPath}, repo, http.MethodGet, image+"/manifests/latest", nil)
	if w.Code != http.StatusOK || w.Body.String() != raw {
		t.Fatalf("restricted tag pull: %d %s", w.Code, w.Body)
	}
	got, err := rt.HeadAsset(t.Context(), repo, globalPath)
	if err != nil || got.ID != old.ID || got.ContentType != old.ContentType {
		t.Fatalf("global row rewritten: %+v, %v", got, err)
	}
	if _, err := rt.HeadAsset(t.Context(), repo, tagAliasPath(image, digest)); err != nil {
		t.Fatal(err)
	}
	if err := rt.DeleteAsset(t.Context(), repo, tagManifestPrefix+image+"/latest"); err != nil {
		t.Fatal(err)
	}
	deleted := plannedRetentionPaths(t, rt, repo)
	if deleted[globalPath] || deleted["blobs/"+layerDigest] {
		t.Fatalf("historical dependency selected for deletion: %v", deleted)
	}
}

func TestProxyDigestIgnoresForgedAliasMediaParameter(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	const image = "team/app"
	raw := `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	path := image + "/manifests/sha256:" + digest
	rt.upstream["v2/"+path] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw)),
			ContentType: defaultManifestContentType + `; charset=utf-8; ARKA-OCI-TAG-ALIAS="1"`}, nil
	}
	alias, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: tagAliasPath(image, digest), Body: strings.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	w := serveTestV2(New(), rt, repo, http.MethodGet, path, nil)
	want := defaultManifestContentType + "; charset=utf-8"
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != want {
		t.Fatalf("digest pull: %d %s %q", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
	global, err := rt.HeadAsset(t.Context(), repo, globalManifestPrefix+digest)
	if err != nil || global.ContentType != want {
		t.Fatalf("stored digest: %+v %v", global, err)
	}
	if got, err := rt.HeadAsset(t.Context(), repo, alias.Path); err != nil || got.ID != alias.ID {
		t.Fatalf("digest pull rewrote its derived alias: %+v %v", got, err)
	}
	// Historical rows may already have untrusted metadata. Retention still
	// treats the global path as independent, even with the old exact parameter.
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: global.Path,
		ContentType: defaultManifestContentType + "; arka-oci-tag-alias=1", Body: strings.NewReader(raw)}); err != nil {
		t.Fatal(err)
	}
	if plannedRetentionPaths(t, rt, repo)[global.Path] {
		t.Fatal("forged parameter made an independent digest reclaimable")
	}
}

func TestProxyManifestRejectsOversizedColdAndCachedContent(t *testing.T) {
	const target = "team/app/manifests/latest"
	raw := strings.Repeat("x", maxManifestBytes+1)
	for _, cached := range []bool{false, true} {
		t.Run(fmt.Sprint(cached), func(t *testing.T) {
			rt := newMockRuntime()
			repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
			if cached {
				_, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: "manifests/tags/team/app/latest", Body: strings.NewReader(raw)})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				rt.upstream["v2/"+target] = func() (*spi.UpstreamResponse, error) {
					return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(strings.NewReader(raw))}, nil
				}
			}
			before := len(rt.assets[repo.ID])
			w := serveTestV2(New(), rt, repo, http.MethodGet, target, nil)
			if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"code":"MANIFEST_INVALID"`) || len(rt.assets[repo.ID]) != before {
				t.Fatalf("oversized pull: %d %s, wrote %d assets", w.Code, w.Body, len(rt.assets[repo.ID])-before)
			}
		})
	}
}
