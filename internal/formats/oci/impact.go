package oci

import (
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.NamedReferenceInspector = (*Driver)(nil)

func (*Driver) InspectNamedReference(data []byte) domain.DirectReferences {
	refs, valid, err := parseManifestReferences(data)
	if err != nil || !valid {
		return domain.DirectReferences{}
	}
	out := domain.DirectReferences{Complete: true, Manifests: len(refs.manifests), Layers: len(refs.layers), Blobs: len(refs.blobs)}
	if refs.subject != "" {
		out.Subject = "sha256:" + refs.subject
	}
	for _, group := range [][]string{refs.manifests, refs.layers, refs.blobs} {
		for _, hash := range group {
			if len(out.Digests) >= 10 {
				return out
			}
			out.Digests = append(out.Digests, "sha256:"+hash)
		}
	}
	return out
}
