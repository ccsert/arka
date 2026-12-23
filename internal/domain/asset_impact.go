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
	Complete                                     bool
	Manifests, Layers, Blobs, Referrers, Missing int
	FirstMissing                                 string
	SharedBlobs, SharedRepositories              int64
}
