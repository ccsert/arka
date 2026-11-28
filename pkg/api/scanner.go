package api

import (
	"encoding/json"
	"time"
)

type ScannerStatus struct {
	Configured         bool       `json:"configured"`
	Connected          bool       `json:"connected"`
	Ready              bool       `json:"ready"`
	Reason             string     `json:"reason,omitempty"`
	SyftVersion        string     `json:"syftVersion,omitempty"`
	GrypeVersion       string     `json:"grypeVersion,omitempty"`
	DBVersion          string     `json:"dbVersion,omitempty"`
	DBSchema           string     `json:"dbSchema,omitempty"`
	DBBuiltAt          *time.Time `json:"dbBuiltAt,omitempty"`
	DBReady            bool       `json:"dbReady"`
	DBAutoUpdate       bool       `json:"dbAutoUpdate"`
	Active             int        `json:"active"`
	MaxConcurrent      int        `json:"maxConcurrent"`
	QueueDepth         int        `json:"queueDepth"`
	MaxQueueDepth      int        `json:"maxQueueDepth"`
	DiskAvailableBytes int64      `json:"diskAvailableBytes"`
	DiskUsedBytes      int64      `json:"diskUsedBytes"`
	DiskReservedBytes  int64      `json:"diskReservedBytes"`
	DiskQuotaBytes     int64      `json:"diskQuotaBytes"`
	DiskReady          bool       `json:"diskReady"`
	QueueRejectedTotal uint64     `json:"queueRejectedTotal"`
	DiskRejectedTotal  uint64     `json:"diskRejectedTotal"`
}

type AssetSBOMInput struct {
	ID           string `path:"id" format:"uuid"`
	Format       string `query:"format" enum:"cyclonedx,spdx" doc:"Return only this SBOM format"`
	RepositoryID string `query:"repositoryId" format:"uuid" doc:"Authorize and resolve this asset through a group repository"`
}

type AssetSBOMDocument struct {
	Format               string          `json:"format" enum:"cyclonedx,spdx"`
	SpecVersion          string          `json:"specVersion"`
	ComponentCount       int             `json:"componentCount"`
	Document             json.RawMessage `json:"document"`
	DocumentSHA256       string          `json:"documentSha256" doc:"SHA-256 of the stored PostgreSQL JSON representation"`
	Source               string          `json:"source" enum:"scanner,uploaded"`
	ScannerEngine        string          `json:"scannerEngine,omitempty"`
	ScannerEngineVersion string          `json:"scannerEngineVersion,omitempty"`
	ScannerDBVersion     string          `json:"scannerDbVersion,omitempty"`
	CreatedAt            time.Time       `json:"createdAt"`
}

type AssetSBOMResponse struct {
	Items          []AssetSBOMDocument    `json:"items"`
	Total          int                    `json:"total"`
	AssetID        string                 `json:"assetId" format:"uuid"`
	RepoID         string                 `json:"repoId" format:"uuid"`
	SHA256         string                 `json:"sha256"`
	PolicyRevision int64                  `json:"policyRevision" doc:"Current revision of the repository used for the request"`
	License        AssetLicenseAssessment `json:"license"`
}
