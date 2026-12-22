package api

import "time"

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
	MergeMembers    bool   `query:"mergeMembers" doc:"Merge visible stored paths for supported groups in path order. Members with no cached file do not contribute a row."`
	IncludeMembers  bool   `query:"includeMembers" doc:"For groups, list accessible leaf repositories in resolution order"`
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

type HTMLReport struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Fragment string `json:"fragment" doc:"Static report body. Render only in a sandboxed frame."`
}

type AssetTreeMember struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type GroupTreeFile struct {
	Path         string    `json:"path"`
	DownloadPath string    `json:"downloadPath" doc:"Download through the group with current permissions and priority."`
	Source       string    `json:"source" doc:"First visible member storing this path at listing time."`
	OtherSources int       `json:"otherSources" doc:"Number of other visible members with this exact stored path."`
	SizeBytes    int64     `json:"sizeBytes"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type AssetTreeResponse struct {
	Merged              bool                     `json:"merged,omitempty"`
	HasProxy            bool                     `json:"hasProxy,omitempty"`
	GroupFiles          []GroupTreeFile          `json:"groupFiles,omitempty"`
	Members             []AssetTreeMember        `json:"members,omitempty"`
	HTMLReports         bool                     `json:"htmlReports,omitempty"`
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
