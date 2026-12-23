package domain

import "time"

type RestoreRequest struct {
	RepoID  RepoID
	PlanID  RetentionPlanID
	ActorID UserID
	Token   RetentionPlanID
}

type RecoveryConflict struct{ Path, Kind, SavedSHA256, CurrentSHA256 string }

type RestoreSummary struct {
	ConflictItems                       []RecoveryConflict
	Dependencies                        *ReferenceGraph
	MetadataBytesDelta                  int64
	MetadataFiles                       int
	Token                               RetentionPlanID
	ExpiresAt, RecoverUntil             time.Time
	RestoredAt                          *time.Time
	Files, Bytes, UsedBytes, QuotaBytes int64
	Conflicts                           int64
	FirstConflict                       string
}

// RecoveryMetadata tracks only generated paths rewritten by a cleanup.
type RecoveryMetadata struct {
	Path, SHA256 string
}

type RecoveryFile struct {
	Unlinked          bool
	Artifact          *Artifact
	Path, ContentType string
	Blob              Blob
}

type RecoveryBatch struct {
	Metadata []RecoveryMetadata
	Summary  RestoreSummary
	Files    []RecoveryFile
}
