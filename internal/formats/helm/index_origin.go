package helm

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const indexBasePrefix = "# arka-helm-index-base-v1: "
const indexOriginPrefix = "# arka-helm-index-origin-v2: "
const queryOriginMarker = "query "
const maxIndexOriginBytes = 8 << 10

// UpstreamETag remains the HTTP validator. The cached index records its
// sanitized final address with the YAML body, including the index filename.
func cleanIndexURL(rawURL string) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	hadQuery := u.ForceQuery || u.RawQuery != ""
	u.User = nil
	u.ForceQuery, u.RawQuery = false, ""
	u.Fragment, u.RawFragment = "", ""
	safeURL := u.String()
	if len(safeURL)+len(indexOriginPrefix)+len(queryOriginMarker)+1 > maxIndexOriginBytes {
		return "", false
	}
	return safeURL, hadQuery
}

func cachedIndexOrigin(index string) (string, bool) {
	line, _, _ := strings.Cut(index, "\n")
	origin, ok := strings.CutPrefix(line, indexOriginPrefix)
	if !ok {
		return "", false
	}
	origin, hadQuery := strings.CutPrefix(origin, queryOriginMarker)
	if safe, _ := cleanIndexURL(origin); safe == origin {
		return origin, hadQuery
	}
	return "", false
}

func indexBase(rawURL string) string {
	origin, _ := cleanIndexURL(rawURL)
	if origin == "" {
		return ""
	}
	return spi.ResolveUpstreamReference(origin, "./")
}

func cachedIndexBase(index string) string {
	if origin, _ := cachedIndexOrigin(index); origin != "" {
		return indexBase(origin)
	}
	// The previous cache format stored only the directory. It still resolves
	// chart links correctly, but cannot verify a final index URL on 304.
	line, _, _ := strings.Cut(index, "\n")
	if base, ok := strings.CutPrefix(line, indexBasePrefix); ok && indexBase(base) == base {
		return base
	}
	return ""
}

func indexValidator(tag string) string {
	// Existing caches can supply a validator for revalidation. Their old URL
	// metadata is never copied to a new asset or forwarded to the upstream.
	if encoded, ok := strings.CutPrefix(tag, "helm-index-origin-v1:"); ok {
		var old struct{ ETag string }
		_ = json.Unmarshal([]byte(encoded), &old)
		return old.ETag
	}
	return tag
}

func lookupProxyIndex(ctx context.Context, rt spi.Runtime, member spi.MetadataMember) (domain.Asset, error) {
	const indexPath = "index.yaml"
	ctx = spi.ProtocolAssetContext(ctx, rt, member.Repository, indexPath)
	return member.Lookup(ctx, rt, indexPath, spi.ProxyCacheOptions{
		Mutable: true, ContentType: "application/x-yaml", MaxBytes: maxIndexBytes,
		Fetch: func(ctx context.Context, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
			return fetchProxyIndex(ctx, rt, repo, relPath)
		},
	})
}

func fetchProxyIndex(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string) (*spi.UpstreamResponse, error) {
	var validator string
	asset, err := rt.HeadAsset(ctx, repo, relPath)
	if err == nil {
		validator = indexValidator(asset.UpstreamETag)
	} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	up, err := fetchHelmUpstream(ctx, rt, repo, relPath, spi.UpstreamFetchOptions{IfNoneMatch: validator})
	if err != nil {
		return nil, err
	}
	if up.StatusCode == http.StatusNotModified && !indexOriginUnchanged(ctx, rt, repo, asset, up.URL) {
		up.Body.Close()
		up, err = fetchHelmUpstream(ctx, rt, repo, relPath, spi.UpstreamFetchOptions{})
		if err != nil {
			return nil, err
		}
		if up.StatusCode == http.StatusNotModified {
			up.Body.Close()
			return nil, domain.UpstreamError("Helm index origin changed without a fresh index body", nil)
		}
	}
	if up.StatusCode == http.StatusOK {
		origin, hadQuery := cleanIndexURL(up.URL)
		if hadQuery {
			origin = queryOriginMarker + origin
		}
		prefix := indexOriginPrefix + origin + "\n"
		up.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(strings.NewReader(prefix), up.Body), up.Body}
	}
	return up, nil
}

func indexOriginUnchanged(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset, finalURL string) bool {
	final, hadQuery := cleanIndexURL(finalURL)
	if final == "" || hadQuery || asset.ID.IsZero() ||
		strings.HasPrefix(asset.UpstreamETag, "helm-index-origin-v1:") {
		return false
	}
	rc, err := spi.OpenMetadataInput(ctx, rt, repo, asset)
	if err != nil {
		return false
	}
	defer rc.Close()
	line, err := bufio.NewReaderSize(rc, maxIndexOriginBytes).ReadSlice('\n')
	if err != nil {
		return false
	}
	cached, cachedHadQuery := cachedIndexOrigin(string(line))
	return !cachedHadQuery && cached == final
}
