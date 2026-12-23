package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// NamedReferenceResolver resolves mutable names only. Formats must reject
// digest references and derived assets; deleting a name is not physical GC.
type NamedReferenceResolver interface {
	NamedReferencePath(name, ref string) (string, bool)
}

// NamedReferenceInspector reads only the reviewed object. It never resolves
// child descriptors or fetches content from upstreams.
type NamedReferenceInspector interface {
	InspectNamedReference([]byte) domain.DirectReferences
}

// ReferenceSource exposes only local paths from one repository. During
// recovery it overlays the batch on the live catalog, without writing it.
type ReferenceSource struct {
	Objects func([]string) (map[string]domain.Asset, error)
	Lookup  func(string) (domain.Asset, error)
	Read    func(domain.Asset) ([]byte, error)
	List    func(prefix string, limit int) ([]domain.Asset, error)
	Preview bool
}

type ReferenceGraphInspector interface {
	NamedReferenceInspector
	IsReferenceRoot(path string) bool
	InspectReferenceGraph(roots []domain.Asset, source ReferenceSource) (domain.ReferenceGraph, []domain.BlobID, error)
}

type SharedReferenceStore interface {
	ReferenceObjects(context.Context, domain.RepoID, []string) (map[string]domain.Asset, error)
	SharedReferences(context.Context, domain.RepoID, []domain.BlobID) (map[domain.BlobID]int64, int64, error)
}
