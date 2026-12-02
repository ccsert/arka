package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func proxyReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, image, digest, filter string) ([]referrerDescriptor, error) {
	endpoint := "v2/" + image + "/referrers/sha256:" + digest
	// Evaluate routing against the request's original query even when a
	// differently encoded form of the same filter already warmed the cache.
	if err := rt.Authorize(spi.ProtocolAssetContext(ctx, rt, repo, endpoint), principal, repo, domain.PermRead); err != nil {
		return nil, err
	}
	cachePath := endpoint
	if filter != "" {
		cachePath += "?" + url.Values{"artifactType": {filter}}.Encode()
	}
	_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, cachePath, spi.ProxyCacheOptions{
		Mutable: true, ContentType: indexContentType, MaxBytes: maxManifestBytes,
		Fetch: func(ctx context.Context, repo domain.Repository, path string) (*spi.UpstreamResponse, error) {
			index, err := fetchReferrers(ctx, rt, repo, endpoint, path, image, digest, filter)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(index)
			if err != nil {
				return nil, err
			}
			return &spi.UpstreamResponse{StatusCode: http.StatusOK, ContentType: indexContentType,
				ContentLength: int64(len(raw)), Body: io.NopCloser(bytes.NewReader(raw))}, nil
		},
	})
	if err != nil || !found {
		return nil, err
	}
	_, body, err := rt.GetAsset(spi.WithInternalAssetRead(ctx), repo, cachePath)
	if domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer body.Close()
	index, err := readReferrersIndex(indexContentType, body)
	if err != nil {
		return nil, err
	}
	ctx = spi.WithoutRoutingQuery(ctx, rt)
	visible := index.Manifests[:0]
	for _, descriptor := range index.Manifests {
		digest, _ := parseSHA256Digest(descriptor.Digest)
		manifestPath := globalManifestPrefix + digest
		allowed, err := visibleListingAsset(ctx, rt, repo, principal, manifestPath)
		if err != nil {
			return nil, err
		}
		if !allowed {
			continue
		}
		_, err = spi.CheckDownloadAllowed(ctx, rt, repo, manifestPath)
		if err == nil || domain.IsCode(err, domain.ErrCodeNotFound) {
			visible = append(visible, descriptor)
		} else if !invisibleReferrer(err) {
			return nil, err
		}
	}
	return visible, nil
}

func fetchReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, endpoint, first, image, digest, filter string) (referrersIndex, error) {
	index := newReferrersIndex()
	accept := http.Header{"Accept": {indexContentType}}
	fetch := func(ctx context.Context, path, resource string) (*spi.UpstreamResponse, error) {
		if smart, ok := rt.(spi.SmartProxyRuntime); ok {
			return smart.FetchUpstreamWithOptions(ctx, repo, path, spi.UpstreamFetchOptions{ResourcePath: resource, Headers: accept})
		}
		return rt.FetchUpstream(ctx, repo, path)
	}
	ctx, cancel := context.WithTimeout(ctx, upstreamTagTimeout)
	defer cancel()
	seen := make(map[string]bool)
	var responseBytes int
	for page := first; page != ""; {
		if seen[page] || len(seen) >= maxUpstreamTagPages {
			return index, domain.UpstreamError("upstream referrers exceeded pagination limits", nil)
		}
		seen[page] = true
		upstream, err := fetch(ctx, page, endpoint)
		if err != nil {
			return index, err
		}
		if page == first && upstream.StatusCode == http.StatusNotFound {
			upstream.Body.Close()
			tagPath := "v2/" + image + "/manifests/" + referrersTag(digest)
			fallback, err := fetch(spi.WithoutRoutingQuery(ctx, rt), tagPath, tagPath)
			if err != nil {
				return index, err
			}
			defer fallback.Body.Close()
			if fallback.StatusCode == http.StatusNotFound {
				return index, nil
			}
			if fallback.StatusCode != http.StatusOK {
				return index, domain.UpstreamError(http.StatusText(fallback.StatusCode), nil)
			}
			legacy, err := readReferrersIndex(fallback.ContentType, fallback.Body)
			if domain.IsCode(err, domain.ErrCodeInvalidInput) {
				return index, nil
			}
			return legacy, err
		}
		if upstream.StatusCode != http.StatusOK {
			upstream.Body.Close()
			return index, domain.UpstreamError(http.StatusText(upstream.StatusCode), nil)
		}
		raw, err := readManifest(upstream.Body)
		upstream.Body.Close()
		if err != nil {
			return index, domain.UpstreamError("read upstream referrers", err)
		}
		responseBytes += len(raw)
		if responseBytes > maxManifestBytes {
			return index, domain.UpstreamError("upstream referrers exceed 16 MiB", nil)
		}
		result, err := readReferrersIndex(upstream.ContentType, bytes.NewReader(raw))
		if err != nil {
			return index, domain.UpstreamError("invalid upstream referrers index", err)
		}
		index.Manifests = append(index.Manifests, result.Manifests...)
		page, err = upstreamListingNext(repo, endpoint, upstream)
		if err != nil {
			return index, err
		}
		if page != "" && filter != "" {
			_, query, _ := strings.Cut(page, "?")
			params, err := url.ParseQuery(query)
			if err != nil {
				return index, domain.UpstreamError("invalid upstream referrers cursor", err)
			}
			params.Set("artifactType", filter)
			page = endpoint + "?" + params.Encode()
		}
	}
	return index, nil
}

func readReferrersIndex(contentType string, body io.Reader) (referrersIndex, error) {
	index := newReferrersIndex()
	raw, err := readManifest(body)
	if err != nil {
		return index, err
	}
	var doc referrersIndex
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if json.Unmarshal(raw, &doc) != nil || doc.SchemaVersion != 2 || doc.Manifests == nil ||
		(doc.MediaType != indexContentType && (doc.MediaType != "" || mediaType != indexContentType)) {
		return index, domain.InvalidInput("invalid OCI referrers index")
	}
	for _, descriptor := range doc.Manifests {
		digest, ok := parseSHA256Digest(descriptor.Digest)
		if !ok || descriptor.MediaType == "" || descriptor.Size < 0 {
			return index, domain.InvalidInput("invalid OCI referrer descriptor")
		}
		descriptor.Digest = "sha256:" + digest
		index.Manifests = append(index.Manifests, descriptor)
	}
	return index, nil
}
