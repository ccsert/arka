package oci

import (
	"context"
	"encoding/json"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type manifestReferences struct {
	manifests []string
	blobs     []string
	layers    []string
	subject   string
}

type imageManifest struct {
	image  string
	digest string
}

type manifestVersion struct {
	digest string
	latest time.Time
	tags   []domain.Asset
}

func (*Driver) RetentionGrouping() domain.RetentionGrouping { return domain.RetentionByManifestDigest }

func (d *Driver) PlanRetention(ctx context.Context, input spi.RetentionInput) (spi.RetentionPlan, error) {
	plan := spi.RetentionPlan{Summary: domain.RetentionSemanticSummary{Grouping: d.RetentionGrouping()}}
	images := make(map[string]map[string]*manifestVersion)
	byDigest := make(map[string]domain.Asset)
	imageDigests := make(map[string]map[string]bool)
	var referrerEntries []domain.Asset
	liveReferrers := make(map[imageManifest]int)
	var legacyTagCandidates []domain.Asset
	var aliases []domain.Asset
	roots := make(map[string][]string)
	protect := func(image, digest string) {
		roots[image] = append(roots[image], digest)
	}
	blobs := make(map[string]domain.Asset)
	complete := true
	for _, asset := range input.Assets {
		if key, ok := parseManifestKey(asset.Path); ok {
			if key.kind == deletedDigestSuffix {
				continue
			}
			if !sha256HexRe.MatchString(asset.SHA256) || key.digest != "" && key.digest != asset.SHA256 {
				complete = false
				continue
			}
			byDigest[asset.SHA256] = asset
			if imageDigests[key.image] == nil {
				imageDigests[key.image] = make(map[string]bool)
			}
			imageDigests[key.image][asset.SHA256] = true
			if key.kind == tagManifestPrefix {
				addManifestVersion(images, key.image, asset)
				if digest, ok := strings.CutPrefix(key.ref, "sha256-"); ok && sha256HexRe.MatchString(digest) {
					legacyTagCandidates = append(legacyTagCandidates, asset)
				}
				continue
			}
			if key.image != "" {
				liveReferrers[imageManifest{key.image, key.digest}]++
			}
			// Only assets with positive derivation evidence can be swept.
			if key.kind == tagAliasSegment && input.Eligible(asset) {
				aliases = append(aliases, asset)
			} else {
				protect(key.image, asset.SHA256)
			}
		} else if digest, ok := strings.CutPrefix(asset.Path, "blobs/"); ok && digest == asset.SHA256 {
			blobs[digest] = asset
		} else if _, _, _, ok := parseReferrerKey(asset.Path); ok {
			referrerEntries = append(referrerEntries, asset)
		}
	}

	// The referrers index is derived from named digest assets. Its cleanup
	// follows their lifetime even if the retention scope excludes index paths.
	entriesByReferrer := make(map[imageManifest][]domain.Asset)
	for _, entry := range referrerEntries {
		if input.Protected != nil && input.Protected(entry.Path) {
			continue
		}
		image, _, digest, _ := parseReferrerKey(entry.Path)
		referrer := imageManifest{image, digest}
		if liveReferrers[referrer] == 0 {
			plan.Delete = append(plan.Delete, entry)
		} else {
			entriesByReferrer[referrer] = append(entriesByReferrer[referrer], entry)
		}
	}

	retainedRoots, removedRoots := make(map[string]bool), make(map[string]bool)
	for image, versions := range images {
		selectManifestVersions(versions, input, &plan, func(digest string) {
			retainedRoots[digest] = true
			protect(image, digest)
		}, removedRoots)
	}
	if len(removedRoots) == 0 && len(aliases) == 0 {
		plan.Summary.RetainedGroups = int64(len(retainedRoots))
		return plan, nil
	}

	// A held tag can outlive the last live tag for its digest. Trace its
	// dependencies in the same image, but never count it towards keep-latest
	// or offer it for deletion a second time.
	if input.RecoveryRoots != nil {
		held, err := input.RecoveryRoots("manifests/")
		if err != nil {
			return spi.RetentionPlan{}, err
		}
		for _, a := range held {
			key, ok := parseManifestKey(a.Path)
			if !ok || key.kind == deletedDigestSuffix {
				continue
			}
			if !sha256HexRe.MatchString(a.SHA256) || key.digest != "" && key.digest != a.SHA256 {
				return spi.RetentionPlan{}, domain.Conflict("invalid protected manifest")
			}
			if _, found := byDigest[a.SHA256]; !found {
				byDigest[a.SHA256] = a
			}
			if imageDigests[key.image] == nil {
				imageDigests[key.image] = make(map[string]bool)
			}
			imageDigests[key.image][a.SHA256] = true
			protect(key.image, a.SHA256)
		}
	}
	graph := make(map[string]manifestReferences, len(byDigest))
	for digest, asset := range byDigest {
		refs, valid, err := readManifestReferences(ctx, input, asset)
		if err != nil {
			return spi.RetentionPlan{}, err
		}
		if !valid {
			complete = false
		}
		for _, child := range refs.manifests {
			if _, known := byDigest[child]; !known {
				complete = false
			}
		}
		// A subject may be uploaded after its referrer, or may have
		// been deleted. Neither makes the known reference graph opaque.
		if _, present := byDigest[refs.subject]; present {
			refs.manifests = append(refs.manifests, refs.subject)
		}
		graph[digest] = refs
	}

	// Reverse subject links are scoped to the image that published the
	// referrer. The shared legacy digest key remains visible to all images.
	legacyTagSubjects := make(map[string]string)
	legacyTagEdges := make(map[string]map[string][]string)
	for _, asset := range legacyTagCandidates {
		key, _ := parseManifestKey(asset.Path)
		subject := strings.TrimPrefix(key.ref, "sha256-")
		for _, child := range graph[asset.SHA256].manifests {
			if graph[child].subject == subject {
				if legacyTagEdges[key.image] == nil {
					legacyTagEdges[key.image] = make(map[string][]string)
				}
				legacyTagEdges[key.image][subject] = append(legacyTagEdges[key.image][subject], asset.SHA256)
				legacyTagSubjects[asset.Path] = subject
				break
			}
		}
	}
	legacy := manifestReachable(graph, roots[""], nil)
	protected := manifestReachable(graph, nil, nil)
	protectedImages := make(map[string]map[string]bool)
	for image, digests := range imageDigests {
		attachments := legacyTagEdges[image]
		if attachments == nil {
			attachments = make(map[string][]string)
		}
		for digest := range digests {
			if subject := graph[digest].subject; subject != "" {
				attachments[subject] = append(attachments[subject], digest)
			}
		}
		imageRoots := append([]string(nil), roots[image]...)
		if image != "" {
			for subject := range attachments {
				if legacy.manifests[subject] {
					imageRoots = append(imageRoots, subject)
				}
			}
		}
		reach := manifestReachable(graph, imageRoots, attachments)
		protectedImages[image] = reach.manifests
		for digest := range reach.manifests {
			protected.manifests[digest] = true
		}
		for digest := range reach.blobs {
			protected.blobs[digest] = true
		}
	}
	candidates := make([]string, 0, len(removedRoots)+len(aliases))
	for digest := range removedRoots {
		candidates = append(candidates, digest)
		if protected.manifests[digest] || !complete {
			retainedRoots[digest] = true
		} else {
			plan.Summary.DeletedGroups++
		}
	}
	plan.Summary.RetainedGroups = int64(len(retainedRoots))
	plan.Delete = slices.DeleteFunc(plan.Delete, func(asset domain.Asset) bool {
		subject, legacyTag := legacyTagSubjects[asset.Path]
		if !legacyTag {
			return false
		}
		key, _ := parseManifestKey(asset.Path)
		return protectedImages[key.image][subject]
	})
	if !complete {
		// An opaque or missing manifest may refer to any stored dependency.
		return plan, nil
	}
	// A digest can be pullable under several image names. Its shared blobs
	// remain protected, while each named alias has its own reachable roots.
	for _, asset := range aliases {
		key, _ := parseManifestKey(asset.Path)
		if !protectedImages[key.image][asset.SHA256] && !legacy.manifests[asset.SHA256] {
			plan.Delete = append(plan.Delete, asset)
			candidates = append(candidates, asset.SHA256)
			referrer := imageManifest{key.image, asset.SHA256}
			liveReferrers[referrer]--
			if liveReferrers[referrer] == 0 {
				plan.Delete = append(plan.Delete, entriesByReferrer[referrer]...)
			}
		}
	}
	removed := manifestReachable(graph, candidates, nil)
	removedLayers := make(map[string]bool)
	for digest, refs := range graph {
		if removed.manifests[digest] {
			for _, layer := range refs.layers {
				removedLayers[layer] = true
			}
		}
	}
	for digest, asset := range blobs {
		if removed.blobs[digest] && protected.blobs[digest] && removedLayers[digest] {
			plan.Summary.ProtectedSharedLayers++
		}
		if removed.blobs[digest] && !protected.blobs[digest] && input.Eligible(asset) {
			plan.Delete = append(plan.Delete, asset)
		}
	}
	return plan, nil
}

func addManifestVersion(images map[string]map[string]*manifestVersion, image string, asset domain.Asset) {
	versions := images[image]
	if versions == nil {
		versions = make(map[string]*manifestVersion)
		images[image] = versions
	}
	version := versions[asset.SHA256]
	if version == nil {
		version = &manifestVersion{digest: asset.SHA256}
		versions[asset.SHA256] = version
	}
	updated := asset.UpdatedAt
	if updated.IsZero() {
		updated = asset.CreatedAt
	}
	if updated.After(version.latest) {
		version.latest = updated
	}
	version.tags = append(version.tags, asset)
}

func selectManifestVersions(versions map[string]*manifestVersion, input spi.RetentionInput, plan *spi.RetentionPlan, retain func(string), removed map[string]bool) {
	ordered := make([]*manifestVersion, 0, len(versions))
	for _, version := range versions {
		ordered = append(ordered, version)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].latest.Equal(ordered[j].latest) {
			return ordered[i].digest < ordered[j].digest
		}
		return ordered[i].latest.After(ordered[j].latest)
	})
	var keep func([]domain.Asset) bool
	if input.NewKeepCheck != nil {
		keep = input.NewKeepCheck()
	}
	for i, version := range ordered {
		if i < input.KeepLastVersions || keep != nil && keep(version.tags) {
			retain(version.digest)
			continue
		}
		for _, tag := range version.tags {
			if input.Eligible(tag) {
				plan.Delete = append(plan.Delete, tag)
				removed[version.digest] = true
			} else {
				retain(version.digest)
			}
		}
	}
}

type referenceDescriptor struct {
	Digest string `json:"digest"`
}

func readManifestReferences(ctx context.Context, input spi.RetentionInput, asset domain.Asset) (manifestReferences, bool, error) {
	var refs manifestReferences
	if asset.SizeBytes > maxManifestBytes {
		return refs, false, nil
	}
	r, err := input.Open(ctx, asset)
	if err != nil {
		return refs, false, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxManifestBytes+1))
	if err != nil {
		return refs, false, err
	}
	return parseManifestReferences(raw)
}

func parseManifestReferences(raw []byte) (manifestReferences, bool, error) {
	var refs manifestReferences
	var data struct {
		SchemaVersion int                   `json:"schemaVersion"`
		Config        *referenceDescriptor  `json:"config"`
		Subject       *referenceDescriptor  `json:"subject"`
		Manifests     []referenceDescriptor `json:"manifests"`
		Blobs         []referenceDescriptor `json:"blobs"`
		Layers        []referenceDescriptor `json:"layers"`
	}
	if len(raw) > maxManifestBytes || json.Unmarshal(raw, &data) != nil || data.SchemaVersion != 2 {
		return refs, false, nil
	}
	valid := true
	add := func(dest *[]string, items []referenceDescriptor) {
		for _, item := range items {
			if digest, ok := parseSHA256Digest(item.Digest); ok {
				*dest = append(*dest, digest)
			} else {
				valid = false
			}
		}
	}
	add(&refs.manifests, data.Manifests)
	add(&refs.layers, data.Layers)
	add(&refs.blobs, data.Blobs)
	if data.Config != nil {
		add(&refs.blobs, []referenceDescriptor{*data.Config})
	}
	if data.Subject != nil {
		var ok bool
		refs.subject, ok = parseSHA256Digest(data.Subject.Digest)
		valid = valid && ok
	}
	return refs, valid, nil
}

type reachableManifestObjects struct {
	manifests map[string]bool
	blobs     map[string]bool
}

func manifestReachable(graph map[string]manifestReferences, stack []string, attachments map[string][]string) reachableManifestObjects {
	stack = append([]string(nil), stack...)
	marked := reachableManifestObjects{manifests: make(map[string]bool), blobs: make(map[string]bool)}
	for len(stack) > 0 {
		digest := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if marked.manifests[digest] {
			continue
		}
		marked.manifests[digest] = true
		refs := graph[digest]
		stack = append(stack, refs.manifests...)
		stack = append(stack, attachments[digest]...)
		for _, blob := range refs.blobs {
			marked.blobs[blob] = true
		}
		for _, layer := range refs.layers {
			marked.blobs[layer] = true
		}
	}
	return marked
}

// Keep all tags and digest aliases of a protected manifest in its image.
// The normal reachability walk then preserves children, referrers and blobs.
// Legacy global manifest keys have no image scope.
func (*Driver) RetentionGuards(assets []domain.Asset, protected func(string) bool) map[string]string {
	guards := make(map[string]string)
	pinned := make(map[imageManifest]string)
	for _, a := range assets {
		if !protected(a.Path) {
			continue
		}
		guards[a.Path] = a.Path
		if image, subject, referrer, ok := parseReferrerKey(a.Path); ok {
			pinned[imageManifest{image, subject}] = a.Path
			pinned[imageManifest{image, referrer}] = a.Path
		}
		if key, ok := parseManifestKey(a.Path); ok && key.kind != deletedDigestSuffix && sha256HexRe.MatchString(a.SHA256) {
			pinned[imageManifest{key.image, a.SHA256}] = a.Path
		}
	}
	if len(pinned) == 0 {
		return guards
	}
	for _, a := range assets {
		if guards[a.Path] != "" {
			continue
		}
		key, ok := parseManifestKey(a.Path)
		if !ok || key.kind == deletedDigestSuffix {
			continue
		}
		anchor := pinned[imageManifest{key.image, a.SHA256}]
		if anchor == "" {
			anchor = pinned[imageManifest{"", a.SHA256}]
		}
		if anchor != "" {
			guards[a.Path] = anchor
		}
	}
	return guards
}
