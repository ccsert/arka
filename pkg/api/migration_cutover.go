package api

import (
	"encoding/json"
	"time"
)

type MigrationSyncRequest struct {
	Since *time.Time `json:"since,omitempty" doc:"Optional saved watermark. A different value is rejected"`
}

type RetryFailedMigrationRequest struct {
	Kind       string   `json:"kind,omitempty" enum:"asset,user,role,privilege,content_selector,routing_rule,repository_config"`
	Repository string   `json:"repository,omitempty" doc:"Source repository name"`
	ItemIDs    []string `json:"itemIds,omitempty" maxItems:"200" doc:"Source reconciliation item IDs, such as asset paths"`
}

type MigrationReconciliationItem struct {
	Kind             string                   `json:"kind" enum:"asset,user,role,privilege,content_selector,routing_rule,repository_config"`
	ItemID           string                   `json:"itemId"`
	Status           string                   `json:"status" enum:"succeeded,failed,manual_required,blocked,skipped"`
	Reason           string                   `json:"reason"`
	ParityBlockers   []MigrationParityBlocker `json:"parityBlockers,omitempty"`
	Expression       string                   `json:"expression" doc:"Original expression excerpt when equivalence could not be established"`
	RetryCount       int                      `json:"retryCount"`
	LastAttemptAt    time.Time                `json:"lastAttemptAt"`
	SourceModifiedAt *time.Time               `json:"sourceModifiedAt"`
}

type MigrationEntityCount struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Total  int64  `json:"total"`
}

type MigrationReconciliationResponse struct {
	JobID              string                        `json:"jobId" format:"uuid"`
	JobStatus          string                        `json:"jobStatus"`
	SourceRepository   string                        `json:"sourceRepository"`
	TargetRepositoryID string                        `json:"targetRepositoryId" format:"uuid"`
	TargetRepository   string                        `json:"targetRepository"`
	Watermark          *time.Time                    `json:"watermark"`
	VerifiedAt         *time.Time                    `json:"verifiedAt"`
	FailedTotal        int64                         `json:"failedTotal"`
	Counts             []MigrationEntityCount        `json:"counts"`
	Items              []MigrationReconciliationItem `json:"items"`
	Total              int64                         `json:"total" doc:"Number of items matching the filters before pagination"`
}

type MigrationCutoverBlocker struct {
	Kind            string                   `json:"kind"`
	ItemID          string                   `json:"itemId"`
	Status          string                   `json:"status" enum:"failed,manual_required,blocked"`
	Reason          string                   `json:"reason"`
	ParityBlockers  []MigrationParityBlocker `json:"parityBlockers,omitempty"`
	Expression      string                   `json:"expression"`
	SuggestedAction string                   `json:"suggestedAction"`
}

type MigrationRepositoryReadiness struct {
	JobID              string                    `json:"jobId" format:"uuid"`
	SourceRepository   string                    `json:"sourceRepository"`
	TargetRepositoryID string                    `json:"targetRepositoryId" format:"uuid"`
	TargetRepository   string                    `json:"targetRepository"`
	Status             string                    `json:"status" enum:"verified,manual_required,blocked"`
	Watermark          *time.Time                `json:"watermark"`
	VerifiedAt         *time.Time                `json:"verifiedAt"`
	Blockers           []MigrationCutoverBlocker `json:"blockers"`
	BlockerTotal       int64                     `json:"blockerTotal"`
}

type MigrationCutoverReadinessResponse struct {
	Items          []MigrationRepositoryReadiness `json:"items"`
	Total          int                            `json:"total"`
	Verified       int                            `json:"verified"`
	ManualRequired int                            `json:"manualRequired"`
	Blocked        int                            `json:"blocked"`
	FailedTotal    int64                          `json:"failedTotal"`
	Watermark      *time.Time                     `json:"watermark" doc:"Oldest complete scan among the returned repositories. Null when any scan is missing"`
	Counts         []MigrationEntityCount         `json:"counts"`
}

// A reconciliation reason can contain a versioned parity record. Both report
// item types expose the structured evidence and keep a readable reason on the wire.
func readMigrationParityReason(reason string, blockers []MigrationParityBlocker) (string, []MigrationParityBlocker) {
	if len(blockers) != 0 || len(reason) == 0 || reason[0] != '{' {
		return reason, blockers
	}
	var record struct {
		Version  int                      `json:"migrationParity"`
		Reason   string                   `json:"reason"`
		Blockers []MigrationParityBlocker `json:"blockers"`
	}
	if err := json.Unmarshal([]byte(reason), &record); err != nil || record.Version != 1 || len(record.Blockers) == 0 {
		return reason, blockers
	}
	return record.Reason, record.Blockers
}

func (item MigrationReconciliationItem) MarshalJSON() ([]byte, error) {
	type wire MigrationReconciliationItem
	item.Reason, item.ParityBlockers = readMigrationParityReason(item.Reason, item.ParityBlockers)
	return json.Marshal(wire(item))
}

func (item MigrationCutoverBlocker) MarshalJSON() ([]byte, error) {
	type wire MigrationCutoverBlocker
	item.Reason, item.ParityBlockers = readMigrationParityReason(item.Reason, item.ParityBlockers)
	return json.Marshal(wire(item))
}
