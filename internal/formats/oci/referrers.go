package oci

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	indexContentType          = "application/vnd.oci.image.index.v1+json"
	dockerManifestContentType = "application/vnd.docker.distribution.manifest.v2+json"
	maxReferrerDescriptors    = 4096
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

type encodedReferrer struct {
	json.RawMessage
	digest string
}

type referrersResponse struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	Manifests     []encodedReferrer `json:"manifests"`
}

func newReferrersIndex() referrersIndex {
	return referrersIndex{SchemaVersion: 2, MediaType: indexContentType, Manifests: []referrerDescriptor{}}
}

func referrersTooLarge() *domain.Error {
	return &domain.Error{Code: domain.ErrCodeInvalidInput, Status: http.StatusRequestEntityTooLarge,
		Message: "OCI referrers index exceeds 4096 descriptors or 16 MiB"}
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
		if isManifestLimit(err) {
			writeOCIError(w, http.StatusRequestEntityTooLarge, "MANIFEST_INVALID", err.Error())
		} else {
			writeDomainOCIErrorWithChallenge(w, err, baseURL, scope)
		}
		return
	}
	w.Header().Set("Content-Type", indexContentType)
	w.Header().Set("Cache-Control", "private, no-store")
	if filter != "" {
		w.Header().Set("OCI-Filters-Applied", "artifactType")
	}
	_ = json.NewEncoder(w).Encode(index)
}

func collectReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, principal domain.Principal, image, subject, filter string) (referrersResponse, error) {
	index := referrersResponse{SchemaVersion: 2, MediaType: indexContentType, Manifests: []encodedReferrer{}}
	members := []domain.Repository{repo}
	if repo.Type == domain.RepoTypeGroup {
		var err error
		members, err = rt.ResolveGroupMembers(ctx, repo, principal)
		if err != nil {
			return index, err
		}
	}
	// Keep the same bound for direct hosted reads and cross-member merges.
	// Encoding uses the same escaping as the response's JSON encoder.
	empty, err := json.Marshal(index)
	if err != nil {
		return index, err
	}
	serialized := len(empty) + 1 // Encoder.Encode adds a trailing newline.
	seen := make(map[string]bool)
	emit := func(descriptor referrerDescriptor) error {
		if seen[descriptor.Digest] {
			return nil
		}
		if len(seen) == maxReferrerDescriptors {
			return referrersTooLarge()
		}
		seen[descriptor.Digest] = true
		if filter != "" && descriptor.ArtifactType != filter {
			return nil
		}
		raw, err := json.Marshal(descriptor)
		if err != nil {
			return err
		}
		serialized += len(raw)
		if len(index.Manifests) != 0 {
			serialized++ // comma
		}
		if serialized > maxManifestBytes {
			return referrersTooLarge()
		}
		// Keep only the bounded encoded payload across members.
		index.Manifests = append(index.Manifests, encodedReferrer{RawMessage: raw, digest: descriptor.Digest})
		return nil
	}
	type groupProxyReferrersResult struct {
		descriptors []referrerDescriptor
		err         error
	}
	var proxyMembers []domain.Repository
	hasLocalMember := false
	for _, member := range members {
		start := len(index.Manifests)
		if member.Type != domain.RepoTypeProxy {
			hasLocalMember = true
			if err := hostedReferrers(ctx, rt, member, image, subject, emit); err != nil {
				return index, err
			}
			entries := index.Manifests[start:]
			sort.Slice(entries, func(i, j int) bool { return entries[i].digest < entries[j].digest })
			continue
		}
		if repo.Type == domain.RepoTypeGroup {
			proxyMembers = append(proxyMembers, member)
			continue
		}
		descriptors, err := proxyReferrers(ctx, rt, member, principal, image, subject, filter)
		if err != nil {
			return index, err
		}
		for _, descriptor := range descriptors {
			if err := emit(descriptor); err != nil {
				return index, err
			}
		}
	}
	if len(proxyMembers) == 0 {
		return index, nil
	}
	groupCtx, cancel := context.WithTimeout(ctx, upstreamTagTimeout)
	defer cancel()
	results := make([]groupProxyReferrersResult, len(proxyMembers))
	sem := make(chan struct{}, min(len(proxyMembers), maxGroupUpstreamConcurrency))
	var wg sync.WaitGroup
	for i, member := range proxyMembers {
		wg.Add(1)
		go func(idx int, m domain.Repository) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-groupCtx.Done():
				results[idx].err = domain.UpstreamError("upstream referrers listing canceled or timed out", groupCtx.Err())
				return
			}
			memberCtx, memberCancel := context.WithTimeout(groupCtx, groupUpstreamMemberTimeout)
			defer memberCancel()
			descriptors, err := proxyReferrers(memberCtx, rt, m, principal, image, subject, filter)
			results[idx] = groupProxyReferrersResult{descriptors: descriptors, err: err}
		}(i, member)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return index, domain.UpstreamError("upstream referrers listing canceled or timed out", err)
	}
	var firstUpstreamErr error
	anyHealthyUpstream := false
	for _, res := range results {
		if res.err != nil {
			if isManifestAccessDenied(res.err) || domain.IsCode(res.err, domain.ErrCodeUnauthorized) {
				continue
			}
			if domain.IsCode(res.err, domain.ErrCodeUpstreamError) {
				if firstUpstreamErr == nil {
					firstUpstreamErr = res.err
				}
				continue
			}
			return index, res.err
		}
		anyHealthyUpstream = true
		for _, descriptor := range res.descriptors {
			if err := emit(descriptor); err != nil {
				return index, err
			}
		}
	}
	if firstUpstreamErr != nil && !hasLocalMember && !anyHealthyUpstream && len(index.Manifests) == 0 {
		return index, firstUpstreamErr
	}
	return index, nil
}

func hostedReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, subject string, emit func(referrerDescriptor) error) error {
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
			if err != nil || !valid {
				return err
			}
			return emit(descriptor)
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
			return emit(descriptor)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return legacyHostedReferrers(ctx, rt, repo, image, subject, emit)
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
func legacyHostedReferrers(ctx context.Context, rt spi.Runtime, repo domain.Repository, image, subject string, emit func(referrerDescriptor) error) error {
	tag, body, err := rt.GetAsset(ctx, repo, tagManifestPrefix+image+"/"+referrersTag(subject))
	if invisibleReferrer(err) {
		return nil
	}
	if err != nil {
		return err
	}
	legacy, err := readReferrersIndex(tag.ContentType, body)
	body.Close()
	if domain.IsCode(err, domain.ErrCodeInvalidInput) && !isManifestLimit(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range legacy.Manifests {
		digest, _ := parseSHA256Digest(entry.Digest)
		asset, live, err := liveHostedReferrer(ctx, rt, repo, image, digest, true)
		if err != nil {
			return err
		}
		if !live {
			continue
		}
		descriptor, valid, err := readHostedReferrer(ctx, rt, repo, asset, subject)
		if err != nil {
			return err
		}
		if valid {
			if err := emit(descriptor); err != nil {
				return err
			}
		}
	}
	return nil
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
