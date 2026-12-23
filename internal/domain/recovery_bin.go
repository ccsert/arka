package domain

import "time"

type RecoveryFilter struct {
	Query, Source                     string
	RepoID                            *RepoID
	ExpiresWithinHours, Limit, Offset int
}

type RecoveryEntry struct {
	PlanID                                    RetentionPlanID
	RepoID                                    RepoID
	Name, Format, Source, Target, MatchedPath string
	RecordedAt, RecoverUntil                  time.Time
	Files, LogicalBytes                       int64
}

type RecoveryPage struct {
	Items                                                        []RecoveryEntry
	Total, Expiring, Files, LogicalBytes, HeldBytes, SharedBytes int64
}
