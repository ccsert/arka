package oci

import (
	"io"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

const (
	maxManifestBytes      = 16 << 20
	tagManifestPrefix     = "manifests/tags/"
	namedManifestPrefix   = "manifests/digests/"
	globalManifestPrefix  = "manifests/sha256/"
	publishedDigestSuffix = "/published"
	// Migrated tag aliases keep their original keys for cutover verification.
	// Persist their provenance with the media type and strip it on protocol reads.
	tagAliasMediaParameter = "; arka-oci-tag-alias=1"
)

type manifestKey struct {
	kind   string
	image  string
	ref    string
	digest string
}

func parseManifestKey(key string) (manifestKey, bool) {
	if digest, ok := strings.CutPrefix(key, globalManifestPrefix); ok {
		return manifestKey{kind: globalManifestPrefix, digest: strings.ToLower(digest)}, sha256HexRe.MatchString(digest)
	}
	for _, prefix := range []string{tagManifestPrefix, namedManifestPrefix} {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		kind := prefix
		if prefix == namedManifestPrefix && strings.HasSuffix(rest, publishedDigestSuffix) {
			rest = strings.TrimSuffix(rest, publishedDigestSuffix)
			kind = publishedDigestSuffix
		}
		sep := strings.LastIndexByte(rest, '/')
		if sep < 0 || !isValidImageName(rest[:sep]) {
			return manifestKey{}, false
		}
		image, ref := rest[:sep], rest[sep+1:]
		if prefix == tagManifestPrefix {
			return manifestKey{kind: kind, image: image, ref: ref}, tagNameRe.MatchString(ref)
		}
		digest, valid := parseSHA256Digest(ref)
		return manifestKey{kind: kind, image: image, ref: "sha256:" + digest, digest: digest}, valid
	}
	return manifestKey{}, false
}

func namedManifestDigestPath(image, digest string) string {
	return namedManifestPrefix + image + "/sha256:" + digest
}

func publishedManifestDigestPath(image, digest string) string {
	return namedManifestDigestPath(image, digest) + publishedDigestSuffix
}

func manifestDigestPaths(image, digest string) []string {
	return []string{publishedManifestDigestPath(image, digest), namedManifestDigestPath(image, digest), globalManifestPrefix + digest}
}

func readManifest(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxManifestBytes+1))
	if len(raw) > maxManifestBytes {
		return nil, &domain.Error{
			Code: domain.ErrCodeInvalidInput, Status: http.StatusRequestEntityTooLarge,
			Message: "OCI manifest exceeds 16 MiB",
		}
	}
	return raw, err
}
