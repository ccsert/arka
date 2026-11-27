package api

type BrowseRepositoryTreeInput struct {
	ID     string `path:"id" format:"uuid"`
	Prefix string `query:"prefix" doc:"Repository-relative directory prefix"`
	Limit  int    `query:"limit" default:"200" minimum:"1" maximum:"500"`
	Cursor string `query:"cursor" doc:"Next cursor returned by the previous page"`
}

type AssetTreeDirectory struct {
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	ItemCount int64  `json:"itemCount" doc:"Number of readable descendant assets"`
}

type AssetTreeResponse struct {
	Prefix       string               `json:"prefix"`
	Directories  []AssetTreeDirectory `json:"directories"`
	Files        []Asset              `json:"files"`
	TotalEntries int64                `json:"totalEntries"`
	HasMore      bool                 `json:"hasMore"`
	NextCursor   string               `json:"nextCursor"`
}
