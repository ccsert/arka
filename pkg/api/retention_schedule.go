package api

import "time"

type RetentionSchedule struct {
	PauseOnBlock bool   `json:"pauseOnBlock,omitempty" doc:"Pause daily cleanup after a blocked plan until explicitly re-enabled"`
	Zone         string `json:"zone" minLength:"1" maxLength:"128" doc:"IANA time zone"`
	Hour         int    `json:"hour" minimum:"0" maximum:"23" doc:"Daily one-hour local window starting at this hour"`
	MaxFiles     int64  `json:"maxFiles" minimum:"1" maximum:"1000000000"`
	MaxBytes     int64  `json:"maxBytes" minimum:"1" maximum:"9007199254740991" doc:"Logical bytes in the full deletion plan"`
	MaxPercent   int64  `json:"maxPercent" minimum:"1" maximum:"100" doc:"Percentage of all repository files before deletion"`
}

type SetRetentionScheduleRequest struct {
	Mode              string             `json:"mode" enum:"manual,daily"`
	ExpectedUpdatedAt time.Time          `json:"expectedUpdatedAt"`
	PlanID            string             `json:"planId,omitempty" format:"uuid" doc:"An unused preview by this administrator, required for daily mode"`
	Schedule          *RetentionSchedule `json:"schedule,omitempty"`
}

type RetentionInventory struct {
	BeforeFiles int64 `json:"beforeFiles"`
	BeforeBytes int64 `json:"beforeBytes"`
	AfterFiles  int64 `json:"afterFiles"`
	AfterBytes  int64 `json:"afterBytes"`
}

type RetentionHistoryEntry struct {
	NamedReferences bool                `json:"namedReferences,omitempty" doc:"Manual target is the subject of a batch of mutable names"`
	ManualTarget    string              `json:"manualTarget,omitempty" doc:"Manually deleted path, with a trailing slash for a directory"`
	Inventory       *RetentionInventory `json:"inventory,omitempty" doc:"Transactional inventory including metadata changes, when recorded"`
	RecoverUntil    *time.Time          `json:"recoverUntil,omitempty"`
	RestoredAt      *time.Time          `json:"restoredAt,omitempty"`
	Versions        []string            `json:"versions,omitempty" doc:"Shared policy versions pinned at evaluation"`
	PlanID          string              `json:"planId"`
	ActorID         string              `json:"actorId,omitempty"`
	Scheduled       bool                `json:"scheduled"`
	RecordedAt      time.Time           `json:"recordedAt"`
	PolicyUpdatedAt time.Time           `json:"policyUpdatedAt"`
	BlockedBy       string              `json:"blockedBy,omitempty" enum:"files,bytes,percent" doc:"No changes were made when present"`
	Files           int64               `json:"files" doc:"Candidate count when blocked, actual file count otherwise"`
	LogicalBytes    int64               `json:"logicalBytes"`
	RepositoryFiles int64               `json:"repositoryFiles,omitempty"`
	Limits          *RetentionSchedule  `json:"limits,omitempty"`
}
type RetentionHistoryList struct {
	Items []RetentionHistoryEntry `json:"items"`
	Total int64                   `json:"total"`
}
type RetentionHistoryItemList struct {
	Items []RetentionCandidate `json:"items"`
	Total int64                `json:"total"`
}
