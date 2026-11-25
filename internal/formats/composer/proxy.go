package composer

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func serveDist(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, coord *spi.Coordinate) error {
	repos, err := memberRepositories(r.Context(), rt, req)
	if err != nil {
		return err
	}
	path := distPath(coord)
	opts := spi.ServeAssetOptions{AllowPresignRedirect: true, ContentTypeOverride: "application/zip"}
	for _, repo := range repos {
		if repo.Type == domain.RepoTypeProxy {
			upstreamPath, redirect, err := distributionSource(r, rt, repo, coord)
			if err != nil {
				return err
			}
			if redirect != "" {
				http.Redirect(w, r, redirect, http.StatusFound)
				return nil
			}
			cache := spi.ProxyCacheOptions{Coordinate: coord, ContentType: "application/zip"}
			if upstreamPath != "" {
				cache.UpstreamPaths = []string{upstreamPath}
			}
			_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, path, cache)
			if err != nil {
				return err
			}
			if !found {
				continue
			}
		}
		if err := spi.ServeAsset(w, r, rt, repo, path, opts); !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	return domain.NotFound("Composer distribution not found")
}

func distributionSource(r *http.Request, rt spi.Runtime, repo domain.Repository, coord *spi.Coordinate) (path, redirect string, err error) {
	entries, err := proxyVersions(r.Context(), rt, repo, coord.Namespace+"/"+coord.Name, isDev(coord.Version))
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	for _, entry := range entries {
		if fieldString(entry["version"]) != coord.Version {
			continue
		}
		var dist distribution
		if err := json.Unmarshal(entry["dist"], &dist); err != nil || dist.Type != "zip" {
			break
		}
		path, redirect = upstreamDistribution(repo, dist.URL)
		break
	}
	return path, redirect, nil
}

func upstreamDistribution(repo domain.Repository, raw string) (string, string) {
	ref, err := url.Parse(raw)
	if err != nil || raw == "" || ref.User != nil || ref.Opaque != "" {
		return "", ""
	}
	if repo.Upstream == nil {
		if ref.Host == "" && ref.Scheme == "" {
			return strings.TrimPrefix(ref.RequestURI(), "/"), ""
		}
		return "", ""
	}
	base, err := url.Parse(strings.TrimRight(repo.Upstream.URL, "/") + "/")
	if err != nil {
		return "", ""
	}
	target := base.ResolveReference(ref)
	if strings.EqualFold(target.Host, base.Host) && target.Scheme == base.Scheme {
		prefix := base.EscapedPath()
		if relative, ok := strings.CutPrefix(target.EscapedPath(), prefix); ok && relative != "" {
			if target.RawQuery != "" {
				relative += "?" + target.RawQuery
			}
			return relative, ""
		}
	}
	// The kernel only fetches paths within its configured upstream. Let clients
	// follow HTTPS distribution links hosted by an external package publisher.
	if target.Scheme == "https" && target.Hostname() != "" && target.User == nil {
		return "", target.String()
	}
	return "", ""
}
