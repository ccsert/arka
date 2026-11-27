package npm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Resolve relative references at the HTTP response URL before storing the packument.
// Absolute upstream URLs, including their escaped path and signed query, remain verbatim.
func proxyPackumentOptions(rt spi.Runtime, pkg string) spi.ProxyCacheOptions {
	opts := packumentOptions(pkg)
	if strings.HasPrefix(pkg, "@") {
		opts.UpstreamPaths = []string{strings.Replace(pkg, "/", "%2f", 1), pkg}
	}
	opts.Fetch = func(ctx context.Context, repo domain.Repository, remote string) (*spi.UpstreamResponse, error) {
		up, err := rt.FetchUpstream(ctx, repo, remote)
		if err != nil || up.StatusCode != 200 {
			return up, err
		}
		baseURL := up.URL
		if baseURL == "" && repo.Upstream != nil {
			baseURL = strings.TrimRight(repo.Upstream.URL, "/") + "/" + remote
		}
		if baseURL == "" {
			return up, nil
		}
		base, err := url.Parse(baseURL)
		if err != nil {
			up.Body.Close()
			return nil, domain.UpstreamError("invalid packument origin", err)
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, opts.MaxBytes+1))
		up.Body.Close()
		if err != nil || int64(len(raw)) > opts.MaxBytes {
			return nil, domain.UpstreamError("failed to read bounded upstream packument", err)
		}
		var doc map[string]json.RawMessage
		var versions map[string]map[string]json.RawMessage
		if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["versions"], &versions) != nil {
			return nil, domain.UpstreamError("invalid upstream packument", nil)
		}
		changed := false
		for _, manifest := range versions {
			dist, _ := parseDistMap(manifest)
			var ref string
			if json.Unmarshal(dist["tarball"], &ref) != nil || ref == "" {
				continue
			}
			u, err := url.Parse(ref)
			if err != nil {
				return nil, domain.UpstreamError("invalid tarball URL", nil)
			}
			if !u.IsAbs() {
				dist["tarball"] = mustMarshalRaw(base.ResolveReference(u).String())
				manifest["dist"] = mustMarshalRaw(dist)
				changed = true
			}
		}
		if changed {
			doc["versions"] = mustMarshalRaw(versions)
			raw, err = json.Marshal(doc)
			if err != nil {
				return nil, err
			}
		}
		up.Body = io.NopCloser(bytes.NewReader(raw))
		return up, nil
	}
	return opts
}

func fetchTarball(rt spi.Runtime, ctx context.Context, repo domain.Repository, cleanPath, reference string) (*spi.UpstreamResponse, error) {
	if reference == "" || repo.Upstream == nil {
		return rt.FetchUpstream(ctx, repo, cleanPath)
	}
	pkg, _, _ := strings.Cut(cleanPath, "/-/")
	return spi.FetchPackageUpstream(ctx, rt, repo, pkg, spi.UpstreamFetchOptions{Reference: reference, ResourcePath: cleanPath})
}

func remoteFilename(reference string) string {
	u, err := url.Parse(reference)
	if err != nil {
		return ""
	}
	filename, err := url.PathUnescape(path.Base(u.EscapedPath()))
	if err != nil || filename == "" || filename == "." || filename == ".." || strings.ContainsAny(filename, "/\\%?#\r\n") {
		return ""
	}
	return filename
}

func packumentKey(rt spi.Runtime, repo domain.Repository, pkg string) string {
	key := pkg + "/packument.json"
	if core.ReleaseWindow(rt, repo).Minutes != 0 {
		return core.ReleaseEvidencePath(repo, key)
	}
	return key
}
