package api

type ListRepositoryAssetsInput struct {
	ID              string `path:"id" format:"uuid"`
	Prefix          string `query:"prefix"`
	Order           string `query:"order" enum:"path,version" doc:"Presentation ordering; version sorts before pagination"`
	ArtifactID      string `query:"artifactId" format:"uuid" doc:"Filter assets belonging to a specific logical artifact"`
	Limit           int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset          int    `query:"offset" default:"0" minimum:"0"`
	IncludeEvidence bool   `query:"includeEvidence" doc:"Include current scan and trusted signature statuses for this page. Requires authentication"`
}

type BrowseRepositoryTreeInput struct {
	ID              string `path:"id" format:"uuid"`
	Prefix          string `query:"prefix" doc:"Repository-relative directory prefix"`
	Order           string `query:"order" enum:"path,version" doc:"Presentation ordering of version-bearing children"`
	Limit           int    `query:"limit" default:"200" minimum:"1" maximum:"500"`
	Cursor          string `query:"cursor" doc:"Next cursor returned by the previous page"`
	Focus           string `query:"focus" doc:"Locate the permitted child containing this exact asset path, independently of the page; requires order=version"`
	IncludeEvidence bool   `query:"includeEvidence" doc:"Include current scan and trusted signature statuses for this page. Requires authentication"`
}

type AssetTreeDirectory struct {
	Name          string `json:"name"`
	Prefix        string `json:"prefix"`
	CompactPrefix string `json:"compactPrefix,omitempty" doc:"Deepest shared directory prefix of readable descendants"`
	ItemCount     int64  `json:"itemCount" doc:"Number of readable descendant assets"`
}

type AssetTreeResponse struct {
	Prefix              string                   `json:"prefix"`
	Directories         []AssetTreeDirectory     `json:"directories"`
	FocusedDirectory    *AssetTreeDirectory      `json:"focusedDirectory,omitempty"`
	FocusedFile         *Asset                   `json:"focusedFile,omitempty"`
	Files               []Asset                  `json:"files"`
	TotalEntries        int64                    `json:"totalEntries"`
	HasMore             bool                     `json:"hasMore"`
	NextCursor          string                   `json:"nextCursor"`
	Evidence            *AssetEvidenceStatusList `json:"evidence,omitempty"`
	EvidenceUnavailable bool                     `json:"evidenceUnavailable,omitempty" doc:"The requested evidence lookup failed. The asset page is still available"`
}
