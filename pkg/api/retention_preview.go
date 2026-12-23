package api

import "time"

// RetentionPreview is informational. No field authorizes an execution.
type RetentionPreview struct {
	GuardedFiles    int64      `json:"guardedFiles,omitempty" doc:"Otherwise eligible files spared by a file hold, build reference or protected directory"`
	Stage           string     `json:"stage" enum:"scanning,planning,storing,completed"`
	Scanned         int64      `json:"scanned"`
	EvaluatedCount  int64      `json:"evaluatedCount"`
	CandidateCount  int64      `json:"candidateCount"`
	LogicalBytes    int64      `json:"logicalBytes"`
	CompanionCount  int64      `json:"companionCount"`
	PolicyUpdatedAt time.Time  `json:"policyUpdatedAt"`
	EvaluatedAt     time.Time  `json:"evaluatedAt"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	Versions        []string   `json:"versions,omitempty"`
}

type RetentionPreviewItem struct {
	Path       string   `json:"path"`
	SizeBytes  int64    `json:"sizeBytes"`
	Policies   []string `json:"policies,omitempty"`
	RuleGroups []int    `json:"ruleGroups,omitempty"`
	Derived    bool     `json:"derived"`
}

type RetentionPreviewPage struct {
	Items []RetentionPreviewItem `json:"items"`
	Total int64                  `json:"total"`
}
