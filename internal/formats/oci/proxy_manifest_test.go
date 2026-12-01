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

type groupDigestRuntime struct {
	*mockRuntime
	limited domain.RepoID
}

func (rt *groupDigestRuntime) HeadAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, error) {
	if repo.ID == rt.limited && path != tagManifestPrefix+"team/app/unrelated" {
		return domain.Asset{}, domain.Forbidden("only the unrelated tag is readable")
	}
	return rt.mockRuntime.HeadAsset(ctx, repo, path)
}

func TestGroupDigestContinuesAfterMemberPermissionDenied(t *testing.T) {
	first := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	second := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
	rt := &groupDigestRuntime{mockRuntime: newMockRuntime(), limited: first.ID}
	rt.groupMap[group.ID] = []domain.Repository{first, second}

	const raw = `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	ref := "team/app/manifests/sha256:" + digest
	key := namedManifestDigestPath("team/app", digest)
	w := serveTestV2(New(), rt, group, http.MethodGet, ref, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"DENIED"`) {
		t.Fatalf("all members missed with a permission denial: %d %s", w.Code, w.Body)
	}
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: second, RelPath: key, Body: strings.NewReader(raw)}); err != nil {
		t.Fatal(err)
	}
	w = serveTestV2(New(), rt, group, http.MethodGet, ref, nil)
	if w.Code != http.StatusOK || w.Body.String() != raw || w.Header().Get("Docker-Content-Digest") != "sha256:"+digest {
		t.Fatalf("later authorized member: %d %s", w.Code, w.Body)
	}
}

type offlineProxyManifestRuntime struct {
	*mockRuntime
	outboundBlocked bool
	deniedPath      string
	policyError     error
}

func (rt *offlineProxyManifestRuntime) ResolveProxyAsset(ctx context.Context, repo domain.Repository, path string, opts spi.ProxyCacheOptions) (domain.Asset, bool, error) {
	if rt.outboundBlocked {
		if asset, err := rt.HeadAsset(ctx, repo, path); err == nil {
			return asset, true, nil
		}
		return domain.Asset{}, false, &domain.Error{Code: domain.ErrCodeUpstreamError, Status: http.StatusServiceUnavailable}
	}
	return spi.ResolveProxyAsset(ctx, rt.mockRuntime, repo, path, opts)
}

func (rt *offlineProxyManifestRuntime) FetchUpstreamWithOptions(ctx context.Context, repo domain.Repository, path string, _ spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	return rt.FetchUpstream(ctx, repo, path)
}

func (rt *offlineProxyManifestRuntime) HeadAsset(ctx context.Context, repo domain.Repository, path string) (domain.Asset, error) {
	if path == rt.deniedPath {
		return domain.Asset{}, domain.Forbidden("cached alias denied")
	}
	return rt.mockRuntime.HeadAsset(ctx, repo, path)
}

func (rt *offlineProxyManifestRuntime) CheckDownload(context.Context, domain.Repository, domain.Asset) error {
	return rt.policyError
}

func TestProxyBlockedOutboundServesOnlyAuthorizedCachedDigestAliases(t *testing.T) {
	rt := &offlineProxyManifestRuntime{mockRuntime: newMockRuntime()}
	repo := domain.Repository{ID: domain.NewRepoID(), Name: "proxy", Type: domain.RepoTypeProxy}
	const image, raw = "team/app", `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	tag := image + "/manifests/latest"
	byDigest := image + "/manifests/sha256:" + digest
	rt.upstream["v2/"+tag] = func() (*spi.UpstreamResponse, error) {
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(raw))}, nil
	}
	d := New()
	if w := serveTestV2(d, rt, repo, http.MethodGet, tag, nil); w.Code != http.StatusOK {
		t.Fatalf("warm tag: %d %s", w.Code, w.Body)
	}
	rt.outboundBlocked = true
	for _, path := range []string{tag, byDigest} {
		if w := serveTestV2(d, rt, repo, http.MethodGet, path, nil); w.Code != http.StatusOK || w.Body.String() != raw {
			t.Fatalf("offline pull %s: %d %s", path, w.Code, w.Body)
		}
	}
	alias := tagAliasPath(image, digest)
	rt.deniedPath = alias
	if w := serveTestV2(d, rt, repo, http.MethodGet, byDigest, nil); w.Code != http.StatusForbidden {
		t.Fatalf("offline unauthorized alias: %d %s", w.Code, w.Body)
	}
	rt.deniedPath = ""
	rt.policyError = domain.Forbidden("download policy denied")
	if w := serveTestV2(d, rt, repo, http.MethodGet, byDigest, nil); w.Code != http.StatusForbidden {
		t.Fatalf("offline download policy: %d %s", w.Code, w.Body)
	}
	rt.policyError = nil

	oversized := strings.Repeat("x", maxManifestBytes+1)
	largeDigest := sha256Hex([]byte(oversized))
	if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: namedManifestDigestPath(image, largeDigest), Body: strings.NewReader(oversized)}); err != nil {
		t.Fatal(err)
	}
	if w := serveTestV2(d, rt, repo, http.MethodHead, image+"/manifests/sha256:"+largeDigest, nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("offline oversized alias: %d %s", w.Code, w.Body)
	}
}

type quarantinedGroupRuntime struct {
	*mockRuntime
	members           []domain.Repository
	quarantinedRepoID domain.RepoID
}

func (rt *quarantinedGroupRuntime) ResolveGroupMembers(context.Context, domain.Repository, domain.Principal) ([]domain.Repository, error) {
	return rt.members, nil
}

func (rt *quarantinedGroupRuntime) CheckDownload(_ context.Context, repo domain.Repository, _ domain.Asset) error {
	if repo.ID == rt.quarantinedRepoID {
		return domain.Quarantined("signature required")
	}
	return nil
}

func TestGroupDigestLookupContinuesPastQuarantinedMember(t *testing.T) {
	m1 := domain.Repository{ID: domain.NewRepoID(), Name: "hosted-quarantined", Type: domain.RepoTypeHosted}
	m2 := domain.Repository{ID: domain.NewRepoID(), Name: "hosted-valid", Type: domain.RepoTypeHosted}
	group := domain.Repository{ID: domain.NewRepoID(), Name: "group", Type: domain.RepoTypeGroup}
	rt := &quarantinedGroupRuntime{
		mockRuntime:       newMockRuntime(),
		members:           []domain.Repository{m1, m2},
		quarantinedRepoID: m1.ID,
	}
	const image, raw = "team/app", `{"schemaVersion":2}`
	digest := sha256Hex([]byte(raw))
	key := namedManifestDigestPath(image, digest)
	for _, repo := range []domain.Repository{m1, m2} {
		if _, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{
			Repository: repo, RelPath: key, ContentType: defaultManifestContentType, Body: strings.NewReader(raw),
		}); err != nil {
			t.Fatal(err)
		}
	}
	d := New()
	if w := serveTestV2(d, rt, group, http.MethodGet, image+"/manifests/sha256:"+digest, nil); w.Code != http.StatusOK || w.Body.String() != raw {
		t.Fatalf("group digest past quarantined member: %d %s", w.Code, w.Body)
	}
	rt.members = []domain.Repository{m1}
	if w := serveTestV2(d, rt, group, http.MethodGet, image+"/manifests/sha256:"+digest, nil); w.Code != http.StatusForbidden {
		t.Fatalf("group digest with only quarantined member: %d %s", w.Code, w.Body)
	}
}
