package domain

type AssetBuildUse struct {
	BuildID            BuildID
	Name, Number, Kind string
}
type AssetImpact struct {
	Dependencies                          *ReferenceGraph
	Direct                                *DirectReferences
	SharedRepositories                    int64
	SharedPaths                           int64
	SharedRepositoryNames                 []string
	RecoveryDays                          int
	Path, SHA256                          string
	SizeBytes                             int64
	Detailed, Held                        bool
	OtherPaths, Siblings, NamedReferences int64
	RelatedPaths                          []string
	Builds                                []AssetBuildUse
	Total                                 int64
}

// DirectReferences describes descriptors in this exact object only.
type DirectReferences struct {
	Complete                 bool
	Manifests, Layers, Blobs int
	Subject                  string
	Digests                  []string
}

// ReferenceGraph counts distinct reachable objects. Shared storage does not
// imply that a different repository can satisfy a missing reference.
type ReferenceGraph struct {
	Topology                                     *ReferenceTopology
	Complete                                     bool
	Manifests, Layers, Blobs, Referrers, Missing int
	FirstMissing                                 string
	SharedBlobs, SharedRepositories              int64
}

// Topology is a bounded view. Truncation never limits the dependency check.
type ReferenceTopology struct {
	Nodes     []ReferenceNode
	Links     []ReferenceLink
	Truncated bool
}

type ReferenceNode struct {
	Kind, Label, Digest, MediaType string
	SizeBytes                      *int64
	Missing                        bool
	BlobID                         BlobID
	SharedRepositories             int64
}

// Source and target are zero-based indices in Nodes.
type ReferenceLink struct{ Source, Target int }
