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

type proxyReferrersIndex struct {
	referrersIndex
	// nil denotes a cache entry created before its source was recorded.
	FallbackTagPath *string `json:"fallbackTagPath,omitempty"`
}

func upstreamReferrersTagPath(image, digest string) string {
	return "v2/" + image + "/manifests/" + referrersTag(digest)
}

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
	tagPath := upstreamReferrersTagPath(image, digest)
	maxCacheBytes := maxManifestBytes + len(tagPath) + 128
	_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, cachePath, spi.ProxyCacheOptions{
		Mutable: true, ContentType: indexContentType, MaxBytes: int64(maxCacheBytes),
		Fetch: func(ctx context.Context, repo domain.Repository, path string) (*spi.UpstreamResponse, error) {
			index, err := fetchReferrers(ctx, rt, repo, endpoint, path, image, digest, filter)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(index)
			if err != nil {
				return nil, err
			}
			if len(raw) > maxCacheBytes {
				return nil, referrersTooLarge()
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
	index, err := decodeReferrersIndex(indexContentType, body, maxCacheBytes)
	if err != nil {
		return nil, err
	}
	ctx = spi.WithoutRoutingQuery(ctx, rt)
	// Older cache rows may have come from the tag. Apply the same check
	// conservatively until those entries are refreshed with provenance.
	if index.FallbackTagPath == nil || *index.FallbackTagPath != "" {
		if index.FallbackTagPath != nil && *index.FallbackTagPath != tagPath {
			return nil, domain.InvalidState("invalid cached OCI referrers source")
		}
		if err := rt.Authorize(spi.ProtocolAssetContext(ctx, rt, repo, tagPath), principal, repo, domain.PermRead); err != nil {
			return nil, err
		}
	}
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

func fetchReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, endpoint, first, image, digest, filter string) (proxyReferrersIndex, error) {
	index := proxyReferrersIndex{referrersIndex: newReferrersIndex(), FallbackTagPath: new("")}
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
			tagPath := upstreamReferrersTagPath(image, digest)
			index.FallbackTagPath = &tagPath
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
			if domain.IsCode(err, domain.ErrCodeInvalidInput) && !isManifestLimit(err) {
				return index, nil
			}
			index.referrersIndex = legacy
			return index, err
		}
		if upstream.StatusCode != http.StatusOK {
			upstream.Body.Close()
			return index, domain.UpstreamError(http.StatusText(upstream.StatusCode), nil)
		}
		raw, err := io.ReadAll(io.LimitReader(upstream.Body, int64(maxManifestBytes-responseBytes)+1))
		upstream.Body.Close()
		if err != nil {
			if isManifestLimit(err) {
				return index, referrersTooLarge()
			}
			return index, domain.UpstreamError("read upstream referrers", err)
		}
		responseBytes += len(raw)
		if responseBytes > maxManifestBytes {
			return index, referrersTooLarge()
		}
		result, err := readReferrersIndex(upstream.ContentType, bytes.NewReader(raw))
		if isManifestLimit(err) {
			return index, err
		}
		if err != nil {
			return index, domain.UpstreamError("invalid upstream referrers index", err)
		}
		if len(index.Manifests)+len(result.Manifests) > maxReferrerDescriptors {
			return index, referrersTooLarge()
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
	index, err := decodeReferrersIndex(contentType, body, maxManifestBytes)
	return index.referrersIndex, err
}

func decodeReferrersIndex(contentType string, body io.Reader, maxBytes int) (proxyReferrersIndex, error) {
	index := proxyReferrersIndex{referrersIndex: newReferrersIndex()}
	raw, err := io.ReadAll(io.LimitReader(body, int64(maxBytes)+1))
	if err != nil {
		return index, err
	}
	if len(raw) > maxBytes {
		return index, referrersTooLarge()
	}
	var doc struct {
		SchemaVersion   int             `json:"schemaVersion"`
		MediaType       string          `json:"mediaType"`
		Manifests       json.RawMessage `json:"manifests"`
		FallbackTagPath *string         `json:"fallbackTagPath"`
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if json.Unmarshal(raw, &doc) != nil || doc.SchemaVersion != 2 || len(doc.Manifests) == 0 || doc.Manifests[0] != '[' ||
		(doc.MediaType != indexContentType && (doc.MediaType != "" || mediaType != indexContentType)) {
		return index, domain.InvalidInput("invalid OCI referrers index")
	}
	index.FallbackTagPath = doc.FallbackTagPath
	decoder := json.NewDecoder(bytes.NewReader(doc.Manifests))
	if _, err := decoder.Token(); err != nil {
		return index, err
	}
	for decoder.More() {
		if len(index.Manifests) == maxReferrerDescriptors {
			return index, referrersTooLarge()
		}
		var descriptor referrerDescriptor
		if err := decoder.Decode(&descriptor); err != nil {
			return index, domain.InvalidInput("invalid OCI referrer descriptor")
		}
		digest, ok := parseSHA256Digest(descriptor.Digest)
		if !ok || descriptor.MediaType == "" || descriptor.Size < 0 {
			return index, domain.InvalidInput("invalid OCI referrer descriptor")
		}
		descriptor.Digest = "sha256:" + digest
		index.Manifests = append(index.Manifests, descriptor)
	}
	return index, nil
}
