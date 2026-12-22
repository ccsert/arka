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
	GuardPath       string               `json:"guardPath,omitempty" doc:"Protected member retaining this group"`
	Conditions      []RetentionCondition `json:"conditions,omitempty"`
	Path            string               `json:"path"`
	Reason          string               `json:"reason" enum:"candidate,excluded,protected,latest,release,build,promoted,age,unknownDownload,recent,outside,unit,dependency,derived,metadata,format"`
	Build           string               `json:"build,omitempty" enum:"build,promoted"`
	ProtectedPrefix string               `json:"protectedPrefix,omitempty"`
	PolicyUpdatedAt time.Time            `json:"policyUpdatedAt"`
	EvaluatedAt     time.Time            `json:"evaluatedAt"`
	Matches         []string             `json:"matches,omitempty" doc:"Cleanup policies meeting all conditions before protection"`
	ProtectedBy     []string             `json:"protectedBy,omitempty"`
	KeptBy          []string             `json:"keptBy,omitempty"`
	Groups          []int                `json:"groups,omitempty"`
}
