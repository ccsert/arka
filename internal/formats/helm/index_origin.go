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
const maxIndexBaseBytes = 8 << 10

// UpstreamETag remains the upstream validator. The cached index's first line
// stores just the public origin and directory, committed with the YAML body.
func indexBase(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	directory := u.ResolveReference(&url.URL{Path: "./"})
	directory.User = nil
	base := directory.String()
	if len(base)+len(indexBasePrefix)+1 > maxIndexBaseBytes {
		return ""
	}
	return base
}

func cachedIndexBase(index string) string {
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
	if up.StatusCode == http.StatusNotModified && !indexBaseUnchanged(ctx, rt, repo, asset, relPath, up.URL) {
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
		prefix := indexBasePrefix + indexBase(up.URL) + "\n"
		up.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(strings.NewReader(prefix), up.Body), up.Body}
	}
	return up, nil
}

func indexBaseUnchanged(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset, relPath, finalURL string) bool {
	// A redirected or query-bearing URL may change while keeping the same
	// directory. Revalidate it with a fresh body since only the directory is stored.
	if repo.Upstream == nil || finalURL != strings.TrimRight(repo.Upstream.URL, "/")+"/"+relPath ||
		strings.HasPrefix(asset.UpstreamETag, "helm-index-origin-v1:") {
		return false
	}
	rc, err := spi.OpenMetadataInput(ctx, rt, repo, asset)
	if err != nil {
		return false
	}
	defer rc.Close()
	line, err := bufio.NewReaderSize(rc, maxIndexBaseBytes).ReadSlice('\n')
	return err == nil && cachedIndexBase(string(line)) == indexBase(finalURL)
}
