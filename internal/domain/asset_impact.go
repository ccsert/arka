package domain

type AssetBuildUse struct {
	BuildID            BuildID
	Name, Number, Kind string
}
type AssetImpact struct {
	Path, SHA256                          string
	SizeBytes                             int64
	Detailed, Held                        bool
	OtherPaths, Siblings, NamedReferences int64
	RelatedPaths                          []string
	Builds                                []AssetBuildUse
	Total                                 int64
}
