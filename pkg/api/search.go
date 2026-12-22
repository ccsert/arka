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
