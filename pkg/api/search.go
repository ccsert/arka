package api

import "time"

type SearchAssetsInput struct {
	Order     string   `query:"order" enum:",version" doc:"Group by format, then use its release ordering before offset pagination. Exact labels are preserved."`
	View      string   `query:"view" enum:",primary,all" doc:"Primary hides format-specific storage internals; all includes them. Exact digests remain searchable."`
	Property  []string `query:"property,explode" nullable:"false" maxItems:"64" doc:"Repeatable exact key=value filters combined with AND"`
	Query     string   `query:"q" doc:"Case-insensitive substring in the asset path, repository, or component coordinates"`
	Format    string   `query:"format"`
	Repo      string   `query:"repo" doc:"Repository name or UUID"`
	Namespace string   `query:"namespace"`
	Name      string   `query:"name"`
	Version   string   `query:"version"`
	SHA256    string   `query:"sha256"`
	SHA1      string   `query:"sha1"`
	MD5       string   `query:"md5"`
	Limit     int      `query:"limit" default:"50" minimum:"1" maximum:"200"`
	CountMode string   `query:"countMode" enum:",exact,bounded" doc:"Exact by default. Bounded pages walk by repository UUID and asset path with fixed scan limits and return a page count with a continuation cursor"`
	Cursor    string   `query:"cursor" doc:"Continue a bounded search using the previous nextCursor and identical filters"`
	Offset    int      `query:"offset" default:"0" minimum:"0"`
}

type SearchAssetItem struct {
	Role         string    `json:"role,omitempty" enum:"primary,variant,metadata,index,evidence,internal"`
	AssetID      string    `json:"assetId" format:"uuid"`
	RepoID       string    `json:"repoId" format:"uuid"`
	RepoName     string    `json:"repoName"`
	Format       string    `json:"format"`
	RepoType     string    `json:"repoType"`
	Path         string    `json:"path"`
	ContentType  string    `json:"contentType"`
	SizeBytes    int64     `json:"sizeBytes"`
	SHA256       string    `json:"sha256"`
	SHA1         string    `json:"sha1"`
	MD5          string    `json:"md5"`
	Namespace    string    `json:"namespace"`
	Name         string    `json:"name"`
	Version      string    `json:"version"`
	DownloadPath string    `json:"downloadPath"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

type SearchAssetList struct {
	Items      []SearchAssetItem `json:"items"`
	Total      int64             `json:"total" doc:"Exact visible match count by default. In bounded mode, the number of items in this page"`
	TotalExact *bool             `json:"totalExact,omitempty" doc:"False for bounded search; omitted for default exact search"`
	NextCursor string            `json:"nextCursor,omitempty" doc:"Continue a bounded search even if this page contains no items"`
}

type AssetReviewInput struct {
	IncludeRevision bool   `query:"includeRevision" doc:"Return a change fingerprint across all matching rows for paged exports"`
	View            string `query:"view" required:"true" enum:"expiring,idle,duplicates,large"`
	RepoID          string `query:"repoId" format:"uuid"`
	Query           string `query:"q" maxLength:"512" doc:"Literal substring of the stored path"`
	SHA256          string `query:"sha256" doc:"Exact digest, for inspecting matching copies"`
	Days            int    `query:"days" minimum:"1" maximum:"3650" default:"90" doc:"Idle days since both last download and last update. Unknown download dates are excluded."`
	MinBytes        int64  `query:"minBytes" minimum:"0" maximum:"9007199254740991" default:"0"`
	Limit           int    `query:"limit" minimum:"1" maximum:"1000" default:"20"`
	Offset          int    `query:"offset" minimum:"0" default:"0"`
}
type ReviewedAsset struct {
	RepoID           string     `json:"repoId"`
	RepoName         string     `json:"repoName"`
	Path             string     `json:"path"`
	SHA256           string     `json:"sha256"`
	SizeBytes        int64      `json:"sizeBytes"`
	Copies           int64      `json:"copies,omitempty" doc:"Catalog-wide count of paths with this digest in duplicate view"`
	UpdatedAt        time.Time  `json:"updatedAt"`
	LastDownloadedAt *time.Time `json:"lastDownloadedAt,omitempty"`
	HoldRevision     int64      `json:"holdRevision" doc:"Revision for this path and digest, including expired holds. Zero when absent."`
	Held             bool       `json:"held" doc:"A matching explicit file hold is active"`
	HeldUntil        *time.Time `json:"heldUntil,omitempty"`
}
type AssetReviewList struct {
	Revision string          `json:"revision,omitempty" doc:"Opaque change detector for a nonempty page, not an execution token"`
	Items    []ReviewedAsset `json:"items"`
	Total    int64           `json:"total"`
}

type RepositoryReportInput struct {
	Paths    []string `query:"paths,explode" maxItems:"20" nullable:"false" doc:"Restrict to these exact stored paths before authorization and pagination"`
	ID       string   `path:"id" format:"uuid"`
	Query    string   `query:"q" maxLength:"512" doc:"Literal substring of the stored report path"`
	Filename string   `query:"filename" maxLength:"512" doc:"Exact filename across all directories"`
	Limit    int      `query:"limit" minimum:"1" maximum:"100" default:"20"`
	Offset   int      `query:"offset" minimum:"0" default:"0"`
}
type RepositoryReport struct {
	Path        string    `json:"path"`
	SizeBytes   int64     `json:"sizeBytes"`
	UpdatedAt   time.Time `json:"updatedAt"`
	Previewable bool      `json:"previewable" doc:"Within the preview size limit. Content and download policies are checked when opened."`
}
type RepositoryReportList struct {
	Items []RepositoryReport `json:"items"`
	Total int64              `json:"total"`
}

type ReviewSpaceTarget struct {
	RepoID       string `json:"repoId" format:"uuid"`
	Path         string `json:"path" minLength:"1"`
	SHA256       string `json:"sha256" pattern:"^[a-f0-9]{64}$"`
	HoldRevision int64  `json:"holdRevision" minimum:"0"`
}

// DuplicateSelection refers to all matching duplicate paths, independent of page.
type DuplicateSelection struct {
	RepoID   string `json:"repoId,omitempty" format:"uuid"`
	Query    string `json:"q,omitempty" maxLength:"512"`
	SHA256   string `json:"sha256,omitempty" pattern:"^[a-f0-9]{64}$"`
	Revision string `json:"revision" minLength:"1" maxLength:"64" doc:"Revision from the filtered duplicate list, or the repository group when protecting files"`
	Total    int64  `json:"total" minimum:"1"`
}

type ReviewSpaceRequest struct {
	Targets    []ReviewSpaceTarget `json:"targets,omitempty" minItems:"1" maxItems:"100" doc:"Provide explicit targets or a duplicate selection, never both"`
	Duplicates *DuplicateSelection `json:"duplicates,omitempty"`
	Offset     int                 `json:"offset,omitempty" minimum:"0" doc:"Object offset for all matching duplicates, 100 objects per page"`
}

type ReviewedRepository struct {
	RepoID       string     `json:"repoId"`
	RepoName     string     `json:"repoName"`
	Paths        int64      `json:"paths"`
	Permanent    int64      `json:"permanent"`
	LatestExpiry *time.Time `json:"latestExpiry,omitempty"`
	Revision     string     `json:"revision"`
}

type ReviewedRepositoryList struct {
	Items []ReviewedRepository `json:"items" nullable:"false"`
	Total int                  `json:"total"`
}

type ReviewedObject struct {
	PoolID     string `json:"poolId" format:"uuid"`
	PoolName   string `json:"poolName"`
	SHA256     string `json:"sha256"`
	State      string `json:"state" enum:"shared,protected,recovery,legacy,exclusive"`
	Selected   int64  `json:"selected"`
	References int64  `json:"references"`
	Bytes      int64  `json:"bytes"`
}

type ReviewSpaceResult struct {
	Repositories    *ReviewedRepositoryList `json:"repositories,omitempty" doc:"Per-repository scope for a duplicate selection"`
	Items           []ReviewedObject        `json:"items" nullable:"false"`
	Total           int                     `json:"total" doc:"Distinct registered blobs, counted separately across storage pools"`
	LogicalBytes    int64                   `json:"logicalBytes"`
	RegisteredBytes int64                   `json:"registeredBytes"`
	ExclusiveBytes  int64                   `json:"exclusiveBytes" doc:"Upper bound for exclusive generation objects without file holds or recovery. Not a cleanup plan or a GC receipt."`
}
