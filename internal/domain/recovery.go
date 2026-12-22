package domain

import "time"

type RestoreRequest struct {
	RepoID  RepoID
	PlanID  RetentionPlanID
	ActorID UserID
	Token   RetentionPlanID
}

type RestoreSummary struct {
	Token                               RetentionPlanID
	ExpiresAt, RecoverUntil             time.Time
	RestoredAt                          *time.Time
	Files, Bytes, UsedBytes, QuotaBytes int64
	Conflicts                           int64
	FirstConflict                       string
}

type RecoveryFile struct {
	Path, ContentType string
	Blob              Blob
}

type RecoveryBatch struct {
	Summary RestoreSummary
	Files   []RecoveryFile
}
