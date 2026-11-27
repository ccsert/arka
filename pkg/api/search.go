package api

import "time"

type SearchAssetsInput struct {
	Query     string `query:"q" doc:"Case-insensitive substring in the asset path, repository, or component coordinates"`
	Format    string `query:"format"`
	Repo      string `query:"repo" doc:"Repository name or UUID"`
	Namespace string `query:"namespace"`
	Name      string `query:"name"`
	Version   string `query:"version"`
	SHA256    string `query:"sha256"`
	SHA1      string `query:"sha1"`
	MD5       string `query:"md5"`
	Limit     int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset    int    `query:"offset" default:"0" minimum:"0"`
}

type SearchAssetItem struct {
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
	Items []SearchAssetItem `json:"items"`
	Total int64             `json:"total"`
}
