package api

import "time"

type SetRetentionProtectionRequest struct {
	ExpectedUpdatedAt time.Time `json:"expectedUpdatedAt"`
	BuildProtection   string    `json:"buildProtection" enum:"off,promoted,all"`
	ProtectedPrefix   string    `json:"protectedPrefix" maxLength:"4096" doc:"Repository-relative directory ending in /, or empty to clear"`
}

type RetentionCondition struct {
	Policy  string `json:"policy,omitempty"`
	Outcome string `json:"outcome" enum:"candidate,outside,age,unknownDownload,recent"`
	Group   int    `json:"group"`
}

type RetentionExplanation struct {
	Held            bool                 `json:"held,omitempty"`
	GuardPath       string               `json:"guardPath,omitempty" doc:"Protected member retaining this group"`
	Conditions      []RetentionCondition `json:"conditions,omitempty"`
	Path            string               `json:"path"`
	Reason          string               `json:"reason" enum:"candidate,excluded,protected,latest,release,hold,build,promoted,age,unknownDownload,recent,outside,unit,dependency,derived,metadata,format"`
	Build           string               `json:"build,omitempty" enum:"build,promoted"`
	ProtectedPrefix string               `json:"protectedPrefix,omitempty"`
	PolicyUpdatedAt time.Time            `json:"policyUpdatedAt"`
	EvaluatedAt     time.Time            `json:"evaluatedAt"`
	Matches         []string             `json:"matches,omitempty" doc:"Cleanup policies meeting all conditions before protection"`
	ProtectedBy     []string             `json:"protectedBy,omitempty"`
	KeptBy          []string             `json:"keptBy,omitempty"`
	Groups          []int                `json:"groups,omitempty"`
}

type RetentionHoldTarget struct {
	Path     string `json:"path" minLength:"1"`
	SHA256   string `json:"sha256" pattern:"^[a-f0-9]{64}$"`
	Revision int64  `json:"revision" minimum:"0" doc:"Zero for creation, otherwise the last reviewed hold revision"`
}
type ChangeRetentionHoldsRequest struct {
	ExtendOnly bool                  `json:"extendOnly,omitempty" doc:"Allow creation and extensions only. Reject release, shortening, or replacing permanent holds."`
	Action     string                `json:"action" enum:"protect,release"`
	Days       int                   `json:"days" minimum:"0" maximum:"3650" doc:"Whole 24-hour periods from now, zero for permanent protection or release"`
	Targets    []RetentionHoldTarget `json:"targets,omitempty" minItems:"1" maxItems:"100"`
	Duplicates *DuplicateSelection   `json:"duplicates,omitempty" doc:"Instead of targets, protect one reviewed duplicate group. Requires extendOnly and a matching repository."`
}
type RetentionHold struct {
	RetentionHoldTarget
	State     string     `json:"state" enum:"active,expiring,expired,unmatched"`
	UpdatedAt time.Time  `json:"updatedAt"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}
type RetentionHoldList struct {
	Items    []RetentionHold `json:"items"`
	Total    int64           `json:"total"`
	Expiring int64           `json:"expiring" doc:"Matching files whose protection ends in the next seven days"`
}
