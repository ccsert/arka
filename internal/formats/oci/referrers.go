package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	indexContentType          = "application/vnd.oci.image.index.v1+json"
	dockerManifestContentType = "application/vnd.docker.distribution.manifest.v2+json"
)

type referrerDescriptor struct {
	MediaType    string            `json:"mediaType"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Annotations  map[string]string `json:"annotations,omitempty"`
	URLs         []string          `json:"urls,omitempty"`
	Data         []byte            `json:"data,omitempty"`
	Platform     json.RawMessage   `json:"platform,omitempty"`
}

type referrersIndex struct {
	SchemaVersion int                  `json:"schemaVersion"`
	MediaType     string               `json:"mediaType"`
	Manifests     []referrerDescriptor `json:"manifests"`
}

func newReferrersIndex() referrersIndex {
	return referrersIndex{SchemaVersion: 2, MediaType: indexContentType, Manifests: []referrerDescriptor{}}
}

func referrersTag(subject string) string { return "sha256-" + subject }

func referrerPrefix(image string) string { return "v2/" + image + "/_referrers/" }

func referrerKey(image, subject, referrer string) string {
	return referrerPrefix(image) + "sha256:" + subject + "/sha256:" + referrer + ".json"
}

func parseReferrerKey(key string) (image, subject, referrer string, ok bool) {
	rest, ok := strings.CutPrefix(key, "v2/")
	if !ok {
		return "", "", "", false
	}
	image, rest, ok = strings.Cut(rest, "/_referrers/")
	if !ok || !isValidImageName(image) {
		return "", "", "", false
	}
	subjectPart, referrerPart, _ := strings.Cut(rest, "/")
	subject, validSubject := parseSHA256Digest(subjectPart)
	referrerPart, hasSuffix := strings.CutSuffix(referrerPart, ".json")
	referrer, validReferrer := parseSHA256Digest(referrerPart)
	return image, subject, referrer, validSubject && validReferrer && hasSuffix
}

func putReferrer(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, subject string, descriptor referrerDescriptor) error {
	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(descriptor); err != nil {
		return err
	}
	_, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository: repo, RelPath: referrerKey(image, subject, strings.TrimPrefix(descriptor.Digest, "sha256:")),
		ContentType: "application/json", Body: &body,
	})
	return err
}

func deleteReferrerEntries(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, digest string) error {
	return walkListingAssets(ctx, rt, repo.ID, referrerPrefix(image), func(asset domain.Asset) error {
		entryImage, _, referrer, ok := parseReferrerKey(asset.Path)
		if ok && entryImage == image && referrer == digest {
			return rt.DeleteAsset(ctx, repo, asset.Path)
		}
		return nil
	})
}

func (*Driver) handleReferrers(w http.ResponseWriter, r *http.Request, repo domain.Repository, principal domain.Principal, route ociRoute, baseURL, scope string, rt spi.Runtime) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeOCIError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		return
	}
	digest, ok := parseSHA256Digest(route.ref)
	if !ok {
		writeOCIError(w, http.StatusBadRequest, "DIGEST_INVALID", "invalid sha256 digest")
		return
	}
	ctx := spi.ProtocolDiscoveryContext(r.Context(), rt)
	if err := rt.Authorize(ctx, principal, repo, domain.PermRead); err != nil {
		writeDomainOCIErrorWithChallenge(w, err, baseURL, scope)
		return
	}
	filter := r.URL.Query().Get("artifactType")
	index, err := collectReferrers(ctx, rt, repo, principal, route.imageName, digest, filter)
	if err != nil {
		writeDomainOCIErrorWithChallenge(w, err, baseURL, scope)
		return
	}
	w.Header().Set("Content-Type", indexContentType)
	w.Header().Set("Cache-Control", "private, no-store")
	if filter != "" {
		w.Header().Set("OCI-Filters-Applied", "artifactType")
	}
	_ = json.NewEncoder(w).Encode(index)
}

func collectReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, image, subject, filter string) (referrersIndex, error) {
	index := newReferrersIndex()
	members := []domain.Repository{repo}
	if repo.Type == domain.RepoTypeGroup {
		var err error
		members, err = rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			return index, err
		}
	}
	seen := make(map[string]bool)
	for _, member := range members {
		var descriptors []referrerDescriptor
		var err error
		if member.Type == domain.RepoTypeProxy {
			descriptors, err = proxyReferrers(ctx, rt, member, principal, image, subject, filter)
		} else {
			descriptors, err = hostedReferrers(ctx, rt, member, image, subject)
		}
		if repo.Type == domain.RepoTypeGroup && (isManifestAccessDenied(err) || domain.IsCode(err, domain.ErrCodeUnauthorized)) {
			continue
		}
		if err != nil {
			return index, err
		}
		for _, descriptor := range descriptors {
			if seen[descriptor.Digest] {
				continue
			}
			seen[descriptor.Digest] = true
			if filter == "" || descriptor.ArtifactType == filter {
				index.Manifests = append(index.Manifests, descriptor)
			}
		}
	}
	return index, nil
}

func hostedReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, subject string) ([]referrerDescriptor, error) {
	var descriptors []referrerDescriptor
	err := walkListingAssets(ctx, rt, repo.ID, referrerPrefix(image)+"sha256:"+subject+"/", func(entry domain.Asset) error {
		entryImage, entrySubject, digest, ok := parseReferrerKey(entry.Path)
		if !ok || entryImage != image || entrySubject != subject {
			return nil
		}
		manifest, live, err := liveHostedReferrer(ctx, rt, repo, image, digest, false)
		if err != nil || !live {
			return err
		}
		// The original manifest is a fallback for scoped readers and for
		// descriptors whose canonical encoding exceeds the manifest limit.
		useManifest := func() error {
			descriptor, valid, err := readHostedReferrer(ctx, rt, repo, manifest, subject)
			if valid {
				descriptors = append(descriptors, descriptor)
			}
			return err
		}
		_, body, err := rt.GetAsset(spi.WithInternalAssetRead(ctx), repo, entry.Path)
		if isManifestAccessDenied(err) {
			return useManifest()
		}
		if invisibleReferrer(err) {
			return nil
		}
		if err != nil {
			return err
		}
		defer body.Close()
		raw, err := readManifest(body)
		if isManifestLimit(err) {
			return useManifest()
		}
		if err != nil {
			return err
		}
		var descriptor referrerDescriptor
		if json.Unmarshal(raw, &descriptor) == nil && descriptor.Digest == "sha256:"+digest && descriptor.Size == manifest.SizeBytes {
			descriptors = append(descriptors, descriptor)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	legacy, err := legacyHostedReferrers(ctx, rt, repo, image, subject, descriptors)
	descriptors = append(descriptors, legacy...)
	sort.Slice(descriptors, func(i, j int) bool { return descriptors[i].Digest < descriptors[j].Digest })
	return descriptors, err
}

func invisibleReferrer(err error) bool {
	return isManifestAccessDenied(err) || domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeUnauthorized)
}

func liveHostedReferrer(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, digest string, includeLegacy bool) (domain.Asset, bool, error) {
	paths := manifestDigestPaths(image, digest)
	// Index entries are only created for image-scoped publications.
	if !includeLegacy {
		paths = paths[:len(paths)-1]
	}
	for _, key := range paths {
		if key == globalManifestPrefix+digest {
			deleted, err := hasDigestDeletion(ctx, rt, repo, image, digest)
			if err != nil || deleted {
				return domain.Asset{}, false, err
			}
		}
		asset, err := spi.CheckDownloadAllowed(ctx, rt, repo, key)
		if err == nil && asset.SHA256 == digest {
			return asset, true, nil
		}
		if err != nil && !invisibleReferrer(err) {
			return domain.Asset{}, false, err
		}
	}
	return domain.Asset{}, false, nil
}

// Existing clients could publish a referrers tag before the API was available.
// Validate each entry against its manifest so stale or mislabeled links are
// invisible and an old tag cannot add an unrelated manifest to the result.
func legacyHostedReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, subject string, indexed []referrerDescriptor) ([]referrerDescriptor, error) {
	tag, body, err := rt.GetAsset(ctx, repo, tagManifestPrefix+image+"/"+referrersTag(subject))
	if invisibleReferrer(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	legacy, err := readReferrersIndex(tag.ContentType, body)
	body.Close()
	if domain.IsCode(err, domain.ErrCodeInvalidInput) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(indexed))
	for _, descriptor := range indexed {
		seen[descriptor.Digest] = true
	}
	var descriptors []referrerDescriptor
	for _, entry := range legacy.Manifests {
		if seen[entry.Digest] {
			continue
		}
		seen[entry.Digest] = true
		digest, _ := parseSHA256Digest(entry.Digest)
		asset, live, err := liveHostedReferrer(ctx, rt, repo, image, digest, true)
		if err != nil {
			return nil, err
		}
		if !live {
			continue
		}
		descriptor, valid, err := readHostedReferrer(ctx, rt, repo, asset, subject)
		if err != nil {
			return nil, err
		}
		if valid {
			descriptors = append(descriptors, descriptor)
		}
	}
	return descriptors, nil
}

func readHostedReferrer(ctx context.Context, rt spi.Runtime, repo domain.Repository, expected domain.Asset, subject string) (referrerDescriptor, bool, error) {
	asset, body, err := rt.GetAsset(ctx, repo, expected.Path)
	if invisibleReferrer(err) {
		return referrerDescriptor{}, false, nil
	}
	if err != nil {
		return referrerDescriptor{}, false, err
	}
	defer body.Close()
	if asset.SHA256 != expected.SHA256 {
		return referrerDescriptor{}, false, nil
	}
	raw, err := readManifest(body)
	if err != nil {
		return referrerDescriptor{}, false, err
	}
	actualSubject, descriptor, err := describeReferrer(raw, asset.ContentType, asset.SHA256)
	return descriptor, err == nil && actualSubject == subject, nil
}
