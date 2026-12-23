package spi

import (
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
