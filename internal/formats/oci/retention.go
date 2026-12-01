package oci

import (
	"context"
	"encoding/json"
	"io"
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
	var manifestRows []domain.Asset
	var namedRoots []string
	blobs := make(map[string]domain.Asset)
	for _, asset := range input.Assets {
		if key, ok := parseManifestKey(asset.Path); ok && sha256HexRe.MatchString(asset.SHA256) {
			if key.digest != "" && key.digest != asset.SHA256 {
				continue
			}
			byDigest[asset.SHA256] = asset
			if key.kind == tagManifestPrefix {
				addManifestVersion(images, key.image, asset)
				continue
			}
			manifestRows = append(manifestRows, asset)
			// Old named digest keys had no provenance and could be explicit publications.
			if key.kind == publishedDigestSuffix || key.kind == namedManifestPrefix && !strings.HasSuffix(asset.ContentType, tagAliasMediaParameter) {
				namedRoots = append(namedRoots, asset.SHA256)
			}
		} else if digest, ok := strings.CutPrefix(asset.Path, "blobs/"); ok && digest == asset.SHA256 {
			blobs[digest] = asset
		}
	}

	retainedRoots, removedRoots := make(map[string]bool), make(map[string]bool)
	for _, versions := range images {
		selectManifestVersions(versions, input, &plan, retainedRoots, removedRoots)
	}
	if len(removedRoots) == 0 {
		plan.Summary.RetainedGroups = int64(len(retainedRoots))
		return plan, nil
	}

	graph := make(map[string]manifestReferences, len(byDigest))
	children := make(map[string]bool)
	complete := true
	for digest, asset := range byDigest {
		refs, valid, err := readManifestReferences(ctx, input, asset)
		if err != nil {
			return spi.RetentionPlan{}, err
		}
		if !valid {
			complete = false
		}
		for _, child := range refs.manifests {
			children[child] = true
			if _, known := byDigest[child]; !known {
				complete = false
			}
		}
		graph[digest] = refs
	}

	protectedRoots := namedRoots
	for digest := range retainedRoots {
		protectedRoots = append(protectedRoots, digest)
	}
	for _, asset := range manifestRows {
		digest := asset.SHA256
		// Legacy global digest rows can be independent publications.
		if !input.Eligible(asset) || strings.HasPrefix(asset.Path, globalManifestPrefix) && !children[digest] && !removedRoots[digest] && !retainedRoots[digest] {
			protectedRoots = append(protectedRoots, digest)
		}
	}
	protected := manifestReachable(graph, protectedRoots)
	removedTags := make([]string, 0, len(removedRoots))
	for digest := range removedRoots {
		removedTags = append(removedTags, digest)
		if protected.manifests[digest] || !complete {
			retainedRoots[digest] = true
		} else {
			plan.Summary.DeletedGroups++
		}
	}
	plan.Summary.RetainedGroups = int64(len(retainedRoots))
	if !complete {
		// An opaque or missing manifest may refer to any stored dependency.
		return plan, nil
	}
	removed := manifestReachable(graph, removedTags)
	for _, asset := range manifestRows {
		digest := asset.SHA256
		if removed.manifests[digest] && !protected.manifests[digest] && input.Eligible(asset) {
			plan.Delete = append(plan.Delete, asset)
		}
	}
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

func selectManifestVersions(versions map[string]*manifestVersion, input spi.RetentionInput, plan *spi.RetentionPlan, retained, removed map[string]bool) {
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
	for i, version := range ordered {
		if i < input.KeepLastVersions {
			retained[version.digest] = true
			continue
		}
		for _, tag := range version.tags {
			if input.Eligible(tag) {
				plan.Delete = append(plan.Delete, tag)
				removed[version.digest] = true
			} else {
				retained[version.digest] = true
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
		add(&refs.manifests, []referenceDescriptor{*data.Subject})
	}
	return refs, valid, nil
}

type reachableManifestObjects struct {
	manifests map[string]bool
	blobs     map[string]bool
}

func manifestReachable(graph map[string]manifestReferences, stack []string) reachableManifestObjects {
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
		for _, blob := range refs.blobs {
			marked.blobs[blob] = true
		}
		for _, layer := range refs.layers {
			marked.blobs[layer] = true
		}
	}
	return marked
}
