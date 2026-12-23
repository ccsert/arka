package api

import "time"

type SetRecoveryDaysRequest struct {
	ExpectedUpdatedAt time.Time `json:"expectedUpdatedAt"`
	Days              int       `json:"days" minimum:"0" maximum:"30" doc:"Protection for future retention runs and reviewed management deletions that request recovery. Zero disables new holds."`
}

type RestoreRetentionRequest struct {
	Action string `json:"action" enum:"preview,restore"`
	Token  string `json:"token,omitempty" format:"uuid" doc:"Latest restore preview token for this plan and administrator"`
}
type RestoreSummary struct {
	Dependencies       *ReferenceGraph `json:"dependencies,omitempty"`
	MetadataBytesDelta int64           `json:"metadataBytesDelta,omitempty" doc:"Projected net change in bytes of rebuilt indexes on a conflict-free preview"`
	MetadataFiles      int             `json:"metadataFiles,omitempty" doc:"Generated indexes checked for changes and rebuilt on restore. Bytes excludes index size changes."`
	Token              string          `json:"token,omitempty"`
	ExpiresAt          *time.Time      `json:"expiresAt,omitempty"`
	RecoverUntil       time.Time       `json:"recoverUntil"`
	RestoredAt         *time.Time      `json:"restoredAt,omitempty"`
	Files              int64           `json:"files"`
	Bytes              int64           `json:"bytes"`
	UsedBytes          int64           `json:"usedBytes,omitempty"`
	QuotaBytes         int64           `json:"quotaBytes,omitempty"`
	Conflicts          int64           `json:"conflicts"`
	FirstConflict      string          `json:"firstConflict,omitempty"`
}
