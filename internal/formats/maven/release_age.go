package maven

import (
	"context"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func checkRelease(ctx context.Context, rt spi.Runtime, repo domain.Repository, dir, version, resource string, age core.ReleaseAge) error {
	if age.Minutes == 0 {
		return nil
	}
	// A metadata document is upstream input; never use it to construct a path outside this artifact.
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\\%?#") {
		return age.Check(resource, time.Time{}, 403)
	}
	if isSnapshotVersion(version) {
		return nil
	}
	pom := path.Join(dir, version, path.Base(dir)+"-"+version+".pom")
	lookup := func() (time.Time, error) {
		up, err := spi.FetchPackageUpstream(ctx, rt, repo, pom, spi.UpstreamFetchOptions{Method: http.MethodHead, ResourcePath: resource})
		if err != nil {
			return time.Time{}, err
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return time.Time{}, nil
		}
		stamp, _ := http.ParseTime(up.Header.Get("Last-Modified"))
		return stamp, nil
	}
	var published time.Time
	var err error
	if verifier, ok := rt.(interface {
		VerifiedReleaseTime(context.Context, domain.Repository, string, func() (time.Time, error)) (time.Time, error)
	}); ok {
		published, err = verifier.VerifiedReleaseTime(ctx, repo, pom, lookup)
	} else {
		published, err = lookup()
	}
	if err != nil {
		if de, ok := domain.AsError(err); ok && (de.Status == 503 || de.Code == domain.ErrCodeForbidden) {
			return err
		}
		published = time.Time{}
	}
	return age.Check(resource, published, http.StatusForbidden)
}

func filteredMetadata(ctx context.Context, rt spi.Runtime, repo domain.Repository, metaPath string, raw []byte, meta *MavenMetadata, age core.ReleaseAge) ([]byte, *MavenMetadata, error) {
	dir := path.Dir(metaPath)
	if age.Minutes == 0 || isSnapshotVersion(path.Base(dir)) {
		return raw, meta, nil
	}
	if meta == nil {
		return nil, nil, domain.UpstreamError("invalid Maven metadata for release age verification", nil)
	}
	if meta.Versioning.Latest == "" && meta.Versioning.Release == "" && len(meta.Versioning.Versions) == 0 {
		return raw, meta, nil
	}
	candidates := meta.Versioning.Versions
	if len(candidates) == 0 {
		candidates = []string{meta.Versioning.Latest, meta.Versioning.Release}
	}
	versions := make(map[string]struct{})
	for _, version := range candidates {
		err := checkRelease(ctx, rt, repo, dir, version, metaPath, age)
		if err == nil {
			versions[version] = struct{}{}
		} else if !domain.IsCode(err, domain.ErrCodeQuarantined) {
			return nil, nil, err
		}
	}
	meta.Versioning.Versions = sortedUniqueVersions(versions)
	meta.Versioning.Latest, meta.Versioning.Release = computeLatestAndRelease(meta.Versioning.Versions)
	out, err := MarshalMavenMetadata(meta)
	return out, meta, err
}
