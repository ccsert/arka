package oci

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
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

// RFC 6838 §4.2 applies the same restricted name to both MIME components.
var restrictedMediaTypeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,126}$`)

// describeReferrer reads subject metadata from the published bytes. A nil size
// distinguishes an omitted size from an explicitly supplied zero.
func describeReferrer(raw []byte, contentType, digest string) (string, referrerDescriptor, error) {
	var doc struct {
		MediaType    string            `json:"mediaType"`
		ArtifactType string            `json:"artifactType"`
		Annotations  map[string]string `json:"annotations"`
		Config       struct {
			MediaType string `json:"mediaType"`
		} `json:"config"`
		Subject json.RawMessage `json:"subject"`
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", referrerDescriptor{}, domain.InvalidInput("invalid manifest JSON")
	}
	if len(doc.Subject) == 0 {
		return "", referrerDescriptor{}, nil
	}
	if mediaType != indexContentType && mediaType != defaultManifestContentType && mediaType != dockerManifestContentType {
		if doc.MediaType != "" {
			mediaType = doc.MediaType
		}
	}
	var subject struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Size      *int64 `json:"size"`
	}
	if err := json.Unmarshal(doc.Subject, &subject); err != nil {
		return "", referrerDescriptor{}, domain.InvalidInput("invalid subject descriptor")
	}
	subjectDigest, ok := parseSHA256Digest(subject.Digest)
	rawBase, _, _ := strings.Cut(subject.MediaType, ";")
	rawType, rawSubtype, rawSlash := strings.Cut(strings.TrimSpace(rawBase), "/")
	subjectMediaType, _, mediaTypeErr := mime.ParseMediaType(subject.MediaType)
	mediaTypePart, subtype, slash := strings.Cut(subjectMediaType, "/")
	if !ok || !rawSlash || !restrictedMediaTypeName.MatchString(rawType) || !restrictedMediaTypeName.MatchString(rawSubtype) ||
		mediaTypeErr != nil || !slash || !restrictedMediaTypeName.MatchString(mediaTypePart) ||
		!restrictedMediaTypeName.MatchString(subtype) || subject.Size == nil || *subject.Size < 0 {
		return "", referrerDescriptor{}, domain.InvalidInput("subject requires a valid mediaType, sha256 digest and non-negative size")
	}
	artifactType := doc.ArtifactType
	if artifactType == "" && mediaType != indexContentType && doc.MediaType != indexContentType {
		artifactType = doc.Config.MediaType
	}
	return subjectDigest, referrerDescriptor{
		MediaType: mediaType, Digest: "sha256:" + digest, Size: int64(len(raw)),
		ArtifactType: artifactType, Annotations: doc.Annotations,
	}, nil
}
