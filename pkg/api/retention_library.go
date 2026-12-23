package api

import "time"

type RetentionDefinition struct {
	Archived      bool      `json:"archived"`
	StateRevision int64     `json:"stateRevision"`
	ID            string    `json:"id" format:"uuid"`
	Name          string    `json:"name"`
	Version       int       `json:"version"`
	PathPrefix    string    `json:"pathPrefix"`
	ProtectOnly   bool      `json:"protectOnly"`
	KeepLatest    int       `json:"keepLatest"`
	MaxAgeDays    int       `json:"maxAgeDays"`
	CreatedAt     time.Time `json:"createdAt"`
	RepoIDs       []string  `json:"repoIds"`
}

type RetentionDefinitionList struct {
	Items []RetentionDefinition `json:"items"`
	Total int                   `json:"total"`
}

type PublishRetentionDefinitionRequest struct {
	Name            string `json:"name" minLength:"1" maxLength:"100"`
	PreviousVersion int    `json:"previousVersion,omitempty" minimum:"0" maximum:"2147483646" doc:"Latest version expected. Omit when publishing a new name."`
	PathPrefix      string `json:"pathPrefix,omitempty" maxLength:"1024" doc:"Directory prefix relative to repository root"`
	AllPaths        bool   `json:"allPaths,omitempty" doc:"Explicit whole-repository scope. Mutually exclusive with pathPrefix."`
	ProtectOnly     bool   `json:"protectOnly,omitempty"`
	KeepLatest      int    `json:"keepLatest,omitempty" minimum:"0" maximum:"10000"`
	MaxAgeDays      int    `json:"maxAgeDays,omitempty" minimum:"0" maximum:"3650"`
}

type ChangeRetentionBindingsRequest struct {
	RepoIDs    []string `json:"repoIds" minItems:"1" maxItems:"100" doc:"Explicit hosted repositories, changed atomically"`
	Action     string   `json:"action" enum:"attach,detach"`
	PreviousID string   `json:"previousId,omitempty" doc:"For explicit version changes, the currently pinned version ID"`
}

type RetentionBindingImpact struct {
	RepoID         string   `json:"repoId" format:"uuid"`
	Status         string   `json:"status" enum:"ready,activeLocal,stale"`
	PausesSchedule bool     `json:"pausesSchedule"`
	Before         int64    `json:"before"`
	After          int64    `json:"after"`
	Added          int64    `json:"added"`
	Removed        int64    `json:"removed"`
	Bytes          int64    `json:"bytes" doc:"Logical bytes selected after the proposed change"`
	Guarded        int64    `json:"guarded"`
	AddedSample    []string `json:"addedSample,omitempty"`
	RemovedSample  []string `json:"removedSample,omitempty"`
}
type RetentionBindingImpactList struct {
	Items []RetentionBindingImpact `json:"items"`
	Total int                      `json:"total"`
}

type BindingImpactJob struct {
	DefinitionID string                         `json:"definitionId"`
	Change       ChangeRetentionBindingsRequest `json:"change"`
	Completed    int                            `json:"completed"`
	Report       *RetentionBindingImpactList    `json:"report,omitempty" doc:"Available on successful job detail only"`
}

type RetentionTotals struct {
	Completed     int64 `json:"completed"`
	Blocked       int64 `json:"blocked"`
	RemovedFiles  int64 `json:"removedFiles"`
	RemovedBytes  int64 `json:"removedBytes"`
	RestoredFiles int64 `json:"restoredFiles"`
	RestoredBytes int64 `json:"restoredBytes"`
}
type RepositoryRetentionTotals struct {
	RepoID string          `json:"repoId"`
	Name   string          `json:"name"`
	Totals RetentionTotals `json:"totals"`
}
type RetentionOverview struct {
	Items  []RepositoryRetentionTotals `json:"items"`
	Total  int64                       `json:"total"`
	Totals RetentionTotals             `json:"totals" doc:"All matching receipts including subsequent restores of those batches. Excludes blocked candidates from removed bytes."`
}

type SetRetentionArchiveRequest struct {
	Archived         bool  `json:"archived"`
	ExpectedRevision int64 `json:"expectedRevision" minimum:"0" doc:"Current stateRevision of the immutable definition"`
}
