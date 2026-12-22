package spi

// NamedReferenceResolver resolves mutable names only. Formats must reject
// digest references and derived assets; deleting a name is not physical GC.
type NamedReferenceResolver interface {
	NamedReferencePath(name, ref string) (string, bool)
}
