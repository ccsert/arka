package api

type PreviewDirectoryDeleteRequest struct {
	Prefix string `json:"prefix" minLength:"1" maxLength:"4096"`
}

type DeleteDirectoryRequest struct {
	Prefix        string `json:"prefix" minLength:"1" maxLength:"4096"`
	ConfirmPrefix string `json:"confirmPrefix" minLength:"1" maxLength:"4096" doc:"Must exactly match the submitted prefix"`
}

type PreviewDirectoryDeleteInput struct {
	ID   string `path:"id" format:"uuid"`
	Body PreviewDirectoryDeleteRequest
}

type DeleteDirectoryInput struct {
	ID   string `path:"id" format:"uuid"`
	Body DeleteDirectoryRequest
}

type DirectoryDeletePreviewResponse struct {
	CompanionCount int64    `json:"companionCount,omitempty" doc:"Deletable metadata, index and evidence files in this directory"`
	Prefix         string   `json:"prefix" doc:"Normalized repository-relative directory prefix"`
	MatchedCount   int64    `json:"matchedCount"`
	TotalBytes     int64    `json:"totalBytes" doc:"Logical size of all matching assets"`
	SamplePaths    []string `json:"samplePaths" doc:"Up to 20 deletable paths in lexical order"`
	DeniedCount    int64    `json:"deniedCount"`
	Allowed        bool     `json:"allowed"`
}

type DirectoryDeleteResponse struct {
	Prefix       string `json:"prefix"`
	DeletedCount int64  `json:"deletedCount"`
	DeletedBytes int64  `json:"deletedBytes" doc:"Logical repository bytes released; shared blobs are reclaimed by GC"`
}
