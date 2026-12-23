package oci

import (
	"maps"
	"slices"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.ReferenceGraphInspector = (*Driver)(nil)

func (*Driver) IsReferenceRoot(path string) bool {
	key, ok := parseManifestKey(path)
	return ok && key.kind == tagManifestPrefix
}

type graphNode struct {
	key   imageManifest
	asset domain.Asset
}

// The preview is bounded independently of the registry's upload limits.
// A restore cannot silently accept truncated results.
const (
	previewManifests = 128
	previewObjects   = 2048
	previewBytes     = 8 << 20
)

func (*Driver) InspectReferenceGraph(roots []domain.Asset, src spi.ReferenceSource) (domain.ReferenceGraph, []domain.BlobID, error) {
	view := newTopology()
	out := domain.ReferenceGraph{Complete: true, Topology: view.view}
	var queue []graphNode
	visited := make(map[imageManifest]bool)
	layers, blobs := map[string]bool{}, map[string]bool{}
	referrers := make(map[imageManifest]bool)
	missing := map[string]bool{}
	var ids []domain.BlobID
	problem := func(digest string) {
		out.Complete = false
		if !missing[digest] {
			missing[digest] = true
			out.Missing++
		}
		if out.FirstMissing == "" || "sha256:"+digest < out.FirstMissing {
			out.FirstMissing = "sha256:" + digest
		}
	}
	enqueue := func(key imageManifest, a domain.Asset) {
		if !visited[key] {
			visited[key] = true
			queue = append(queue, graphNode{key, a})
		}
	}
	for _, a := range roots {
		key, ok := parseManifestKey(a.Path)
		if !ok || key.kind == deletedDigestSuffix {
			continue
		}
		if key.digest != "" && key.digest != a.SHA256 {
			problem(key.digest)
			continue
		}
		if key.kind == tagManifestPrefix {
			view.tag(key, a.SHA256)
		}
		if !src.Preview && key.kind == tagManifestPrefix {
			alias, err := resolveGraphManifest(src, imageManifest{key.image, a.SHA256})
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return out, nil, err
			}
			if err != nil || alias.SHA256 != a.SHA256 {
				problem(a.SHA256)
			}
		}
		enqueue(imageManifest{key.image, a.SHA256}, a)
	}
	// Resolve children using the same image-specific keys and deletion
	// marker as a digest pull. An unrelated image's alias cannot qualify.
	var readBytes int64
	for len(queue) > 0 {
		if src.Preview && (len(visited) > previewManifests || len(layers)+len(blobs) > previewObjects) {
			out.Complete = false
			break
		}
		node := queue[0]
		queue = queue[1:]
		key, a := node.key, node.asset
		if a.Path == "" {
			var err error
			a, err = resolveGraphManifest(src, key)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				view.missing(key)
				problem(key.digest)
				continue
			}
			if err != nil {
				return out, nil, err
			}
		}
		if a.SHA256 != key.digest {
			view.missing(key)
			problem(key.digest)
			continue
		}
		readBytes += a.SizeBytes
		if a.SizeBytes > maxManifestBytes || src.Preview && readBytes > previewBytes {
			out.Complete = false
			break
		}
		raw, err := src.Read(a)
		if err != nil {
			return out, nil, err
		}
		refs, valid, err := parseManifestReferences(raw)
		if err != nil {
			return out, nil, err
		}
		if !valid {
			out.Complete = false
			continue
		}
		out.Manifests++
		view.describe(key, a, refs, raw)
		for _, child := range refs.manifests {
			enqueue(imageManifest{key.image, child}, domain.Asset{})
		}
		if refs.subject != "" {
			referrers[key] = true
			enqueue(imageManifest{key.image, refs.subject}, domain.Asset{})
		}
		for _, digest := range refs.layers {
			layers[digest] = true
		}
		for _, digest := range refs.blobs {
			blobs[digest] = true
		}
		if key.image == "" {
			continue
		}
		// Reverse edges include native OCI subject attachments, not a claim
		// about their artifact type or signature trust.
		prefix := referrerPrefix(key.image) + "sha256:" + key.digest + "/"
		limit := maxReferrerDescriptors
		if src.Preview {
			limit = previewManifests
		}
		entries, err := src.List(prefix, limit+1)
		if err != nil {
			return out, nil, err
		}
		if len(entries) > limit {
			out.Complete = false
			break
		}
		for _, entry := range entries {
			image, subject, digest, ok := parseReferrerKey(entry.Path)
			if ok && image == key.image && subject == key.digest {
				view.connect(view.manifest(key), view.manifest(imageManifest{image, digest}))
				enqueue(imageManifest{image, digest}, domain.Asset{})
			}
		}
	}
	out.Layers, out.Blobs, out.Referrers = len(layers), len(blobs), len(referrers)
	if src.Preview && len(layers)+len(blobs) > previewObjects {
		out.Complete = false
		return out, nil, nil
	}
	maps.Copy(blobs, layers)
	paths := make([]string, 0, len(blobs))
	for digest := range blobs {
		paths = append(paths, "blobs/"+digest)
	}
	for chunk := range slices.Chunk(paths, 512) {
		objects, err := src.Objects(chunk)
		if err != nil {
			return out, nil, err
		}
		for _, path := range chunk {
			digest := path[len("blobs/"):]
			a, ok := objects[path]
			view.object(digest, a, !ok || a.SHA256 != digest)
			if !ok || a.SHA256 != digest {
				problem(digest)
				continue
			}
			ids = append(ids, a.BlobID)
		}
	}
	return out, ids, nil
}

func resolveGraphManifest(src spi.ReferenceSource, key imageManifest) (domain.Asset, error) {
	for _, p := range manifestDigestPaths(key.image, key.digest) {
		if p == globalManifestPrefix+key.digest {
			_, err := src.Lookup(namedManifestDigestPath(key.image, key.digest) + deletedDigestSuffix)
			if err == nil {
				break
			}
			if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return domain.Asset{}, err
			}
		}
		a, err := src.Lookup(p)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			continue
		}
		return a, err
	}
	return domain.Asset{}, domain.NotFound("manifest dependency unavailable")
}
