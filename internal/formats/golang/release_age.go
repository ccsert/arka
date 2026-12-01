package golang

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func matureInfo(ctx context.Context, rt spi.Runtime, repo domain.Repository, module, version string, age core.ReleaseAge) ([]byte, error) {
	var published time.Time
	var raw []byte
	if spi.ValidPackageSemver(strings.TrimPrefix(version, "v")) && strings.HasPrefix(version, "v") {
		p := module + "/@v/" + EscapePath(version) + ".info"
		key := core.ReleaseEvidencePath(repo, p)
		evidence := core.WithProxyResourcePath(core.ReleaseEvidenceContext(ctx), key, p)
		var err error
		raw, err = spi.ReadProxyAsset(evidence, rt, repo, key, spi.ProxyCacheOptions{UpstreamPaths: []string{p}, ContentType: "application/json", MaxBytes: 1 << 20})
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
		var info versionInfo
		if json.Unmarshal(raw, &info) == nil && info.Version == version {
			published, _ = time.Parse(time.RFC3339Nano, info.Time)
			published, err = core.ObserveReleaseTime(ctx, rt, repo, p, published)
			if err != nil {
				return nil, err
			}
		}
	}
	return raw, age.Check(module+"@"+version, published, http.StatusForbidden)
}

func matureVersions(ctx context.Context, rt spi.Runtime, repo domain.Repository, module string, age core.ReleaseAge) ([]string, error) {
	raw, err := spi.ReadProxyAsset(core.ReleaseEvidenceContext(ctx), rt, repo, module+"/@v/list", spi.ProxyCacheOptions{Mutable: true, ContentType: "text/plain", MaxBytes: 8 << 20})
	if err != nil {
		return nil, err
	}
	var versions []string
	seen := make(map[string]bool)
	for _, version := range strings.Fields(string(raw)) {
		if seen[version] {
			continue
		}
		seen[version] = true
		_, err := matureInfo(ctx, rt, repo, module, version, age)
		if err == nil {
			versions = append(versions, version)
		} else if !domain.IsCode(err, domain.ErrCodeQuarantined) {
			return nil, err
		}
	}
	sortVersions(versions)
	return versions, nil
}

func matureLatest(ctx context.Context, rt spi.Runtime, repo domain.Repository, module string, age core.ReleaseAge) ([]byte, error) {
	// Pseudo-versions are permitted at @latest even if the version list is empty.
	raw, err := spi.ReadProxyAsset(core.ReleaseEvidenceContext(ctx), rt, repo, module+"/@latest", spi.ProxyCacheOptions{Mutable: true, ContentType: "application/json", MaxBytes: 1 << 20})
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	var latest versionInfo
	if err == nil && json.Unmarshal(raw, &latest) == nil {
		info, e := matureInfo(ctx, rt, repo, module, latest.Version, age)
		if e == nil {
			return info, nil
		}
		if !domain.IsCode(e, domain.ErrCodeQuarantined) {
			return nil, e
		}
	}
	versions, err := matureVersions(ctx, rt, repo, module, age)
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	best := ""
	for _, v := range versions {
		if best == "" || compareLatestPreference(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return nil, &domain.Error{Code: domain.ErrCodeQuarantined, Status: 404, Message: "no mature Go module version"}
	}
	return matureInfo(ctx, rt, repo, module, best, age)
}

func serveGatedProxy(w http.ResponseWriter, r *http.Request, repo domain.Repository, p parsedGoPath, rt spi.Runtime, age core.ReleaseAge) bool {
	ctx := r.Context()
	var err error
	switch p.kind {
	case routeList:
		var versions []string
		versions, err = matureVersions(ctx, rt, repo, p.escapedModule, age)
		if err == nil {
			body := strings.Join(versions, "\n")
			if body != "" {
				body += "\n"
			}
			writeText(w, r, body)
		}
	case routeLatest:
		var raw []byte
		raw, err = matureLatest(ctx, rt, repo, p.escapedModule, age)
		if err == nil {
			writeJSONBytes(w, r, raw)
		}
	default:
		var raw []byte
		raw, err = matureInfo(ctx, rt, repo, p.escapedModule, p.version, age)
		if err == nil {
			if p.kind != routeInfo {
				return false
			}
			// Serve the canonical asset through its ordinary authorization, range and download guard.
			want := fmt.Sprintf("%x", sha256.Sum256(raw))
			var asset domain.Asset
			var found bool
			asset, found, err = spi.ResolveProxyAsset(ctx, rt, repo, p.cleanPath, spi.ProxyCacheOptions{
				Coordinate: buildCoord(p), ContentType: "application/json", ExpectedSHA256: want,
				Fetch: func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error) {
					return &spi.UpstreamResponse{StatusCode: 200, ContentType: "application/json", Body: io.NopCloser(bytes.NewReader(raw))}, nil
				},
			})
			if err == nil && (!found || asset.SHA256 != want) {
				err = domain.Quarantined("cached version info differs from verified commit time evidence")
			}
			if err == nil {
				err = spi.ServeAsset(w, r, rt, repo, p.cleanPath, spi.ServeAssetOptions{})
			}
		}
	}
	if err != nil {
		core.NoStore(w)
		writeError(w, err)
	}
	return true
}
