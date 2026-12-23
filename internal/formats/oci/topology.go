package oci

import (
	"encoding/json"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// Keep rendering budgets separate from reachability limits. Recovery must
// check all objects, even when only a subset can be displayed.
const (
	maxViewNodes = 384
	maxViewLinks = 768
)

type topologyBuilder struct {
	view    *domain.ReferenceTopology
	indices map[string]int
	links   map[domain.ReferenceLink]bool
}

func newTopology() *topologyBuilder {
	return &topologyBuilder{view: &domain.ReferenceTopology{}, indices: map[string]int{}, links: map[domain.ReferenceLink]bool{}}
}

func (b *topologyBuilder) node(key, kind, digest string) int {
	if i, ok := b.indices[key]; ok {
		return i
	}
	if len(b.view.Nodes) >= maxViewNodes {
		b.view.Truncated = true
		return -1
	}
	i := len(b.view.Nodes)
	b.indices[key] = i
	b.view.Nodes = append(b.view.Nodes, domain.ReferenceNode{Kind: kind, Digest: "sha256:" + digest})
	return i
}

func (b *topologyBuilder) manifest(k imageManifest) int {
	return b.node("manifest/"+k.image+"/"+k.digest, "manifest", k.digest)
}

func (b *topologyBuilder) connect(from, to int) {
	if from < 0 || to < 0 {
		return
	}
	link := domain.ReferenceLink{Source: from, Target: to}
	if b.links[link] {
		return
	}
	if len(b.links) >= maxViewLinks {
		b.view.Truncated = true
		return
	}
	b.links[link] = true
	b.view.Links = append(b.view.Links, link)
}

func (b *topologyBuilder) tag(k manifestKey, digest string) {
	name := k.image + ":" + k.ref
	i := b.node("tag/"+name, "tag", digest)
	if i < 0 {
		return
	}
	b.view.Nodes[i].Label = name
	b.connect(i, b.manifest(imageManifest{k.image, digest}))
}

func (b *topologyBuilder) object(digest string, a domain.Asset, missing bool) {
	if i, ok := b.indices["blob/"+digest]; ok {
		n := &b.view.Nodes[i]
		n.Missing = missing
		if !missing {
			n.SizeBytes = new(a.SizeBytes)
			n.BlobID = a.BlobID
		}
	}
}

func (b *topologyBuilder) missing(k imageManifest) {
	if i := b.manifest(k); i >= 0 {
		b.view.Nodes[i].Missing = true
	}
}

func displayText(s string) string {
	if len(s) > 160 || strings.ContainsAny(s, "\r\n\t") {
		return ""
	}
	return s
}

// Platform and media labels are optional display hints. Only references
// already validated by parseManifestReferences can create dependencies.
func (b *topologyBuilder) describe(k imageManifest, a domain.Asset, refs manifestReferences, raw []byte) {
	i := b.manifest(k)
	if i < 0 {
		return
	}
	n := &b.view.Nodes[i]
	n.SizeBytes = new(a.SizeBytes)
	n.MediaType = displayText(a.ContentType)
	var info struct {
		ArtifactType string               `json:"artifactType"`
		Config       *referenceDescriptor `json:"config"`
		Manifests    []struct {
			Platform struct{ OS, Architecture, Variant string } `json:"platform"`
		} `json:"manifests"`
	}
	if len(raw) <= 1<<20 {
		if err := json.Unmarshal(raw, &info); err != nil {
			info.Manifests = nil
			info.ArtifactType = ""
			info.Config = nil
		}
	}
	if len(refs.manifests) > 0 {
		n.Kind = "index"
	}
	if refs.subject != "" {
		n.Kind = "attachment"
		if label := displayText(info.ArtifactType); label != "" {
			n.MediaType = label
		}
		b.connect(b.manifest(imageManifest{k.image, refs.subject}), i)
	}
	for pos, digest := range refs.manifests {
		child := b.manifest(imageManifest{k.image, digest})
		b.connect(i, child)
		if child >= 0 && pos < len(info.Manifests) {
			p := info.Manifests[pos].Platform
			if p.OS != "" && p.Architecture != "" && p.OS != "unknown" && p.Architecture != "unknown" {
				b.view.Nodes[child].Label = displayText(strings.TrimSuffix(p.OS+"/"+p.Architecture+"/"+p.Variant, "/"))
			}
		}
	}
	for _, digest := range refs.layers {
		b.connect(i, b.node("blob/"+digest, "layer", digest))
	}
	for _, digest := range refs.blobs {
		kind := "blob"
		if info.Config != nil && info.Config.Digest == "sha256:"+digest {
			kind = "config"
		}
		b.connect(i, b.node("blob/"+digest, kind, digest))
	}
}
