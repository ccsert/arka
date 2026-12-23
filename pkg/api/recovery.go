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
	ConflictItems      []RecoveryConflict `json:"conflictItems,omitempty" doc:"Up to 10 conflicts, occupied paths before index changes"`
	Dependencies       *ReferenceGraph    `json:"dependencies,omitempty"`
	MetadataBytesDelta int64              `json:"metadataBytesDelta,omitempty" doc:"Projected net change in bytes of rebuilt indexes on a conflict-free preview"`
	MetadataFiles      int                `json:"metadataFiles,omitempty" doc:"Generated indexes checked for changes and rebuilt on restore. Bytes excludes index size changes."`
	Token              string             `json:"token,omitempty"`
	ExpiresAt          *time.Time         `json:"expiresAt,omitempty"`
	RecoverUntil       time.Time          `json:"recoverUntil"`
	RestoredAt         *time.Time         `json:"restoredAt,omitempty"`
	Files              int64              `json:"files"`
	Bytes              int64              `json:"bytes"`
	UsedBytes          int64              `json:"usedBytes,omitempty"`
	QuotaBytes         int64              `json:"quotaBytes,omitempty"`
	Conflicts          int64              `json:"conflicts"`
	FirstConflict      string             `json:"firstConflict,omitempty"`
}

type RecoveryEntry struct {
	PlanID       string    `json:"planId" format:"uuid"`
	RepoID       string    `json:"repoId" format:"uuid"`
	Name         string    `json:"name"`
	Format       string    `json:"format"`
	Source       string    `json:"source" enum:"scheduled,manual,file,directory,tags"`
	Target       string    `json:"target,omitempty"`
	MatchedPath  string    `json:"matchedPath,omitempty" doc:"First path containing the search text. Restoration always covers the entire batch."`
	RecordedAt   time.Time `json:"recordedAt"`
	RecoverUntil time.Time `json:"recoverUntil"`
	Files        int64     `json:"files"`
	LogicalBytes int64     `json:"logicalBytes"`
}

type RecoveryPage struct {
	Items        []RecoveryEntry `json:"items"`
	Total        int64           `json:"total"`
	Expiring     int64           `json:"expiring" doc:"Matching batches expiring within 24 hours"`
	Files        int64           `json:"files"`
	LogicalBytes int64           `json:"logicalBytes" doc:"Sum across all files in all matching batches"`
	HeldBytes    int64           `json:"heldBytes" doc:"Unique matching blob bytes without live assets. Other batches may also hold them. Not a GC estimate."`
	SharedBytes  int64           `json:"sharedBytes" doc:"Unique matching blob bytes still referenced by live assets"`
}

type RecoveryConflict struct {
	Path          string `json:"path"`
	Kind          string `json:"kind" enum:"occupied,index_changed,index_missing"`
	SavedSHA256   string `json:"savedSha256" doc:"Deleted file digest or expected post-cleanup index digest"`
	CurrentSHA256 string `json:"currentSha256,omitempty"`
}
