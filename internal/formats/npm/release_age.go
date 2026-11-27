package npm

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func packumentOptions(pkg string) spi.ProxyCacheOptions {
	return spi.ProxyCacheOptions{Mutable: true, UpstreamPaths: []string{pkg}, ContentType: "application/json", MaxBytes: 64 << 20}
}

type releasePackument struct {
	Versions map[string]map[string]json.RawMessage
	Time     map[string]string
}

func filterReleases(raw []byte, pkg string, age core.ReleaseAge) ([]byte, error) {
	var doc map[string]json.RawMessage
	var catalog releasePackument
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(raw, &catalog) != nil || catalog.Versions == nil {
		return nil, domain.UpstreamError("invalid upstream packument", nil)
	}
	best := ""
	for version := range catalog.Versions {
		published, _ := time.Parse(time.RFC3339Nano, catalog.Time[version])
		if age.Check(version, published, http.StatusNotFound) != nil {
			delete(catalog.Versions, version)
			delete(catalog.Time, version)
			continue
		}
		if best == "" || spi.ComparePackageSemver(version, best) > 0 {
			best = version
		}
	}
	if best == "" {
		return nil, &domain.Error{Code: domain.ErrCodeQuarantined, Status: 404, Message: "no mature release for " + pkg}
	}
	var tags map[string]string
	_ = json.Unmarshal(doc["dist-tags"], &tags)
	for tag, v := range tags {
		if _, ok := catalog.Versions[v]; !ok {
			tags[tag] = best
		}
	}
	doc["dist-tags"] = mustMarshalRaw(tags)
	doc["versions"] = mustMarshalRaw(catalog.Versions)
	doc["time"] = mustMarshalRaw(catalog.Time)
	delete(doc, "_attachments")
	return json.Marshal(doc)
}

// Resolve the version using the upstream manifest. Filenames alone are not release evidence.
func tarballManifest(ctx context.Context, rt spi.Runtime, repo domain.Repository, cleanPath string) (string, string, time.Time, error) {
	pkg, _, ok := strings.Cut(cleanPath, "/-/")
	if !ok {
		return "", "", time.Time{}, domain.NotFound("invalid tarball path")
	}
	raw, err := spi.ReadProxyAsset(core.ReleaseEvidenceContext(ctx), rt, repo, pkg+"/packument.json", packumentOptions(pkg))
	if err != nil {
		return "", "", time.Time{}, err
	}
	var catalog releasePackument
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return "", "", time.Time{}, domain.UpstreamError("invalid upstream packument", err)
	}
	_, name := splitScopeAndName(pkg)
	filename := path.Base(cleanPath)
	var version, reference string
	for v, manifest := range catalog.Versions {
		if resolveTarballFilename(name, v, manifest) != filename && defaultTarballFilename(name, v) != filename {
			continue
		}
		if version != "" {
			return "", "", time.Time{}, domain.UpstreamError("ambiguous tarball filename", nil)
		}
		version = v
		dist, _ := parseDistMap(manifest)
		_ = json.Unmarshal(dist["tarball"], &reference)
	}
	published, _ := time.Parse(time.RFC3339Nano, catalog.Time[version])
	return version, reference, published, nil
}
