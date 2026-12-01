package oci

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type publicationRuntime struct {
	*mockRuntime
	inPublication bool
	failPath      string
}

func (rt *publicationRuntime) WithPublication(ctx context.Context, repo domain.RepoID, fn func(context.Context) error) error {
	before := maps.Clone(rt.assets[repo])
	rt.inPublication = true
	defer func() { rt.inPublication = false }()
	if err := fn(ctx); err != nil {
		rt.assets[repo] = before
		return err
	}
	return nil
}

func (rt *publicationRuntime) DeleteAsset(ctx context.Context, repo domain.Repository, path string) error {
	if !rt.inPublication {
		return errors.New("delete outside publication")
	}
	if rt.failPath == path {
		return domain.Forbidden("restricted manifest path")
	}
	return rt.mockRuntime.DeleteAsset(ctx, repo, path)
}

func TestDigestDeleteRollsBackAndPreservesSharedLegacyManifest(t *testing.T) {
	d := New()
	rt := &publicationRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const raw = `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	for _, target := range []string{"team/app/manifests/latest", "team/app/manifests/stable",
		"team/app/manifests/sha256:" + digest, "other/app/manifests/stable"} {
		if w := serveTestV2(d, rt, repo, http.MethodPut, target, strings.NewReader(raw)); w.Code != http.StatusCreated {
			t.Fatalf("PUT %s: %d %s", target, w.Code, w.Body)
		}
	}
	for _, key := range []string{namedManifestDigestPath("team/app", digest), globalManifestPrefix + digest} {
		if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: key, Body: strings.NewReader(raw)}); err != nil {
			t.Fatal(err)
		}
	}
	target := "team/app/manifests/sha256:" + digest
	rt.failPath = "manifests/tags/team/app/stable"
	if w := serveTestV2(d, rt, repo, http.MethodDelete, target, nil); w.Code != http.StatusForbidden {
		t.Fatalf("failed DELETE: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{target, "team/app/manifests/latest", "team/app/manifests/stable"} {
		if w := serveTestV2(d, rt, repo, http.MethodGet, path, nil); w.Code != http.StatusOK {
			t.Fatalf("rollback lost %s: %d %s", path, w.Code, w.Body)
		}
	}
	rt.failPath = ""
	if w := serveTestV2(d, rt, repo, http.MethodDelete, target, nil); w.Code != http.StatusAccepted {
		t.Fatalf("DELETE: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{target, "team/app/manifests/latest", "team/app/manifests/stable"} {
		if w := serveTestV2(d, rt, repo, http.MethodGet, path, nil); w.Code != http.StatusNotFound {
			t.Errorf("GET after deletion %s: %d %s", path, w.Code, w.Body)
		}
	}
	if a, err := rt.HeadAsset(t.Context(), repo, globalManifestPrefix+digest); err != nil || a.SHA256 != digest {
		t.Errorf("shared legacy manifest changed: %+v, %v", a, err)
	}
	if w := serveTestV2(d, rt, repo, http.MethodGet, "other/app/manifests/sha256:"+digest, nil); w.Code != http.StatusOK || w.Body.String() != raw {
		t.Errorf("other image digest: %d %s", w.Code, w.Body)
	}
}

func TestLegacyGlobalDeleteMasksOnlyTargetAndRepublishClearsMarker(t *testing.T) {
	d := New()
	rt := &publicationRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "hosted", Type: domain.RepoTypeHosted}
	const raw = `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	global, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: globalManifestPrefix + digest, Body: strings.NewReader(raw)})
	if err != nil {
		t.Fatal(err)
	}
	a, b := "team/a/manifests/sha256:"+digest, "team/b/manifests/sha256:"+digest
	check := func(method, target string, body *strings.Reader, want int) {
		t.Helper()
		w := serveTestV2(d, rt, repo, method, target, body)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body)
		}
	}
	check(http.MethodGet, a, strings.NewReader(""), http.StatusOK)
	check(http.MethodGet, b, strings.NewReader(""), http.StatusOK)
	check(http.MethodDelete, a, strings.NewReader(""), http.StatusAccepted)
	check(http.MethodGet, a, strings.NewReader(""), http.StatusNotFound)
	check(http.MethodHead, a, strings.NewReader(""), http.StatusNotFound)
	check(http.MethodGet, b, strings.NewReader(""), http.StatusOK)
	kept, err := rt.HeadAsset(t.Context(), repo, global.Path)
	if err != nil || kept.ID != global.ID {
		t.Fatalf("global manifest changed: %+v, %v", kept, err)
	}
	check(http.MethodPut, a, strings.NewReader(raw), http.StatusCreated)
	marker := namedManifestDigestPath("team/a", digest) + deletedDigestSuffix
	if _, err := rt.HeadAsset(t.Context(), repo, marker); !domain.IsCode(err, domain.ErrCodeNotFound) {
		t.Fatalf("republish left deletion marker: %v", err)
	}
	check(http.MethodGet, a, strings.NewReader(""), http.StatusOK)
}
