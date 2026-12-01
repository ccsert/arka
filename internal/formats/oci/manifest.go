package oci

import (
	"io"
	"mime"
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
	tagAliasSegment       = "/tags/"
	deletedDigestSuffix   = "/deleted"
	// Older releases used this parameter. It carries no trusted provenance.
	legacyAliasParameter       = "arka-oci-tag-alias"
	defaultManifestContentType = "application/vnd.oci.image.manifest.v1+json"
)

type manifestKey struct {
	kind   string
	image  string
	ref    string
	digest string
}

func parseManifestKey(key string) (manifestKey, bool) {
	if rest, ok := strings.CutPrefix(key, globalManifestPrefix); ok {
		digest, image, alias := strings.Cut(rest, tagAliasSegment)
		if alias {
			digest, valid := parseSHA256Digest("sha256:" + digest)
			return manifestKey{kind: tagAliasSegment, image: image, ref: "sha256:" + digest, digest: digest}, valid && isValidImageName(image)
		}
		return manifestKey{kind: globalManifestPrefix, digest: strings.ToLower(rest)}, sha256HexRe.MatchString(rest)
	}
	for _, prefix := range []string{tagManifestPrefix, namedManifestPrefix} {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		kind := prefix
		if prefix == namedManifestPrefix {
			for _, suffix := range []string{publishedDigestSuffix, deletedDigestSuffix} {
				if value, ok := strings.CutSuffix(rest, suffix); ok {
					rest, kind = value, suffix
					break
				}
			}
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

func tagAliasPath(image, digest string) string {
	return globalManifestPrefix + digest + tagAliasSegment + image
}

func manifestDigestPaths(image, digest string) []string {
	named := namedManifestDigestPath(image, digest)
	return []string{publishedManifestDigestPath(image, digest), named, tagAliasPath(image, digest), globalManifestPrefix + digest}
}

func manifestContentType(raw string) string {
	mediaType, parameters, err := mime.ParseMediaType(raw)
	if err != nil {
		base, _, _ := strings.Cut(raw, ";")
		mediaType, _, err = mime.ParseMediaType(base)
		if err != nil {
			return defaultManifestContentType
		}
		parameters = nil
	}
	delete(parameters, legacyAliasParameter)
	if result := mime.FormatMediaType(mediaType, parameters); result != "" {
		return result
	}
	return defaultManifestContentType
}

func manifestTooLarge() *domain.Error {
	return &domain.Error{
		Code: domain.ErrCodeInvalidInput, Status: http.StatusRequestEntityTooLarge,
		Message: "OCI manifest exceeds 16 MiB",
	}
}

func readManifest(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxManifestBytes+1))
	if len(raw) > maxManifestBytes {
		return nil, manifestTooLarge()
	}
	return raw, err
}
