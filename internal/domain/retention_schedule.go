package domain

import (
	"time"
	_ "time/tzdata"
)

// All three ceilings apply to the combined plan, including derived paths.
type RetentionSchedule struct {
	Zone       string
	Hour       int
	MaxFiles   int64
	MaxBytes   int64
	MaxPercent int64
}

func (s RetentionSchedule) Location() (*time.Location, error) {
	if s.Hour < 0 || s.Hour > 23 || s.MaxFiles <= 0 || s.MaxBytes <= 0 || s.MaxPercent < 1 || s.MaxPercent > 100 || s.Zone == "" || s.Zone == "Local" {
		return nil, InvalidInput("provide an explicit time zone, daily hour and positive cleanup limits")
	}
	loc, err := time.LoadLocation(s.Zone)
	if err != nil {
		return nil, InvalidInput("unknown retention time zone")
	}
	return loc, nil
}

func (s RetentionSchedule) Excess(r RetentionRunResult) string {
	switch {
	case r.DeletedAssets > s.MaxFiles:
		return "files"
	case r.ReclaimedBytes < 0 || r.ReclaimedBytes > s.MaxBytes:
		return "bytes"
	case r.DeletedAssets > r.RepositoryFiles*s.MaxPercent/100:
		return "percent"
	}
	return ""
}

type RetentionScheduleChange struct {
	RepoID   RepoID
	ActorID  UserID
	PlanID   RetentionPlanID
	Expected time.Time
	Schedule *RetentionSchedule
}

type RetentionHistoryEntry struct {
	RecoverUntil, RestoredAt      *time.Time
	Versions                      []string
	ID                            RetentionPlanID
	ActorID                       UserID
	RecordedAt, PolicyUpdatedAt   time.Time
	BlockedBy                     string
	Files, Bytes, RepositoryFiles int64
	Limit                         *RetentionSchedule
}
