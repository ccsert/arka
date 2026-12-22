package api

import "time"

type PropertyEntry struct {
	Key   string `json:"key" pattern:"^[A-Za-z0-9._-]{1,128}$"`
	Value string `json:"value" maxLength:"1024"`
}

type AssetPropertyInput struct {
	ID      string `path:"id" format:"uuid"`
	AssetID string `path:"assetId" format:"uuid"`
}

type DeleteAssetPropertyInput struct {
	AssetPropertyInput
	Key string `path:"key" pattern:"^[A-Za-z0-9._-]{1,128}$"`
}

type SetAssetPropertiesRequest struct {
	Properties []PropertyEntry `json:"properties" maxItems:"64"`
	Mode       string          `json:"mode,omitempty" enum:"merge,replace" default:"merge"`
}

type SetAssetPropertiesInput struct {
	AssetPropertyInput
	Body SetAssetPropertiesRequest
}

type PropertyList struct {
	Items []PropertyEntry `json:"items"`
	Total int             `json:"total"`
}

type BuildArtifactReference struct {
	RepositoryID string `json:"repositoryId" format:"uuid"`
	AssetID      string `json:"assetId,omitempty" format:"uuid"`
	Path         string `json:"path,omitempty" maxLength:"4096" doc:"Used to locate the asset when assetId is absent"`
	SHA256       string `json:"sha256,omitempty" pattern:"^[A-Fa-f0-9]{64}$"`
	ModuleName   string `json:"moduleName,omitempty" maxLength:"512"`
}

type BuildArtifact struct {
	RepositoryID string  `json:"repositoryId" format:"uuid"`
	AssetID      *string `json:"assetId,omitempty" format:"uuid"`
	Path         string  `json:"path"`
	SHA256       string  `json:"sha256"`
	ModuleName   string  `json:"moduleName,omitempty"`
	SizeBytes    int64   `json:"sizeBytes"`
}

type BuildDependency struct {
	RepositoryID *string `json:"repositoryId,omitempty" doc:"Repository UUID; omitted or empty for external dependencies"`
	Path         string  `json:"path" minLength:"1" maxLength:"4096"`
	SHA256       string  `json:"sha256,omitempty" doc:"Derived from the stored asset when omitted for a repository dependency" pattern:"^[A-Fa-f0-9]{64}$"`
	Scope        string  `json:"scope,omitempty" maxLength:"128"`
	ModuleName   string  `json:"moduleName,omitempty" maxLength:"512"`
}

type CreateBuildRequest struct {
	Name         string                   `json:"name" minLength:"1" maxLength:"256"`
	Number       string                   `json:"number" minLength:"1" maxLength:"128"`
	Status       string                   `json:"status" minLength:"1" maxLength:"64"`
	VCSURL       string                   `json:"vcsUrl,omitempty" maxLength:"2048"`
	VCSRevision  string                   `json:"vcsRevision,omitempty" maxLength:"256"`
	VCSBranch    string                   `json:"vcsBranch,omitempty" maxLength:"256"`
	CIURL        string                   `json:"ciUrl,omitempty" maxLength:"2048"`
	StartedAt    *time.Time               `json:"startedAt,omitempty"`
	Artifacts    []BuildArtifactReference `json:"artifacts" minItems:"1" maxItems:"1000"`
	Dependencies []BuildDependency        `json:"dependencies,omitempty" maxItems:"1000"`
	Properties   []PropertyEntry          `json:"properties,omitempty" maxItems:"64"`
}

type CreateBuildInput struct{ Body CreateBuildRequest }

type BuildInput struct {
	ID string `path:"id" format:"uuid"`
}

type ListBuildsInput struct {
	Name     string   `query:"name" maxLength:"256" doc:"Exact build name"`
	Property []string `query:"property,explode" nullable:"false" maxItems:"64" doc:"Repeatable exact key=value filters combined with AND"`
	Limit    int      `query:"limit" default:"50" minimum:"1" maximum:"200"`
	Offset   int      `query:"offset" default:"0" minimum:"0"`
}

type BuildSummary struct {
	ID            string     `json:"id" format:"uuid"`
	Name          string     `json:"name"`
	Number        string     `json:"number"`
	Status        string     `json:"status"`
	VCSURL        string     `json:"vcsUrl,omitempty"`
	VCSRevision   string     `json:"vcsRevision,omitempty"`
	VCSBranch     string     `json:"vcsBranch,omitempty"`
	CIURL         string     `json:"ciUrl,omitempty"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	CreatedBy     *string    `json:"createdBy,omitempty" format:"uuid"`
	CreatedAt     time.Time  `json:"createdAt"`
	ArtifactCount int        `json:"artifactCount"`
}

type BuildPromotionTargets struct {
	SourceRepositoryID  string   `json:"sourceRepositoryId" format:"uuid"`
	TargetRepositoryIDs []string `json:"targetRepositoryIds"`
}

type BuildDetail struct {
	CanDelete        bool                    `json:"canDelete,omitempty" doc:"Build detail permission hint. Deletion always rechecks authorization."`
	PromotionTargets []BuildPromotionTargets `json:"promotionTargets,omitempty" doc:"Path-authorized source and target pairs for planning. Policy checks still apply."`
	BuildSummary
	Artifacts    []BuildArtifact   `json:"artifacts"`
	Dependencies []BuildDependency `json:"dependencies"`
	Properties   []PropertyEntry   `json:"properties"`
	Promotions   []BuildPromotion  `json:"promotions"`
}

type BuildList struct {
	Items []BuildSummary `json:"items"`
	Total int64          `json:"total"`
}

type PromoteBuildRequest struct {
	SourceRepositoryID string          `json:"sourceRepositoryId" format:"uuid"`
	TargetRepositoryID string          `json:"targetRepositoryId" format:"uuid"`
	DryRun             bool            `json:"dryRun,omitempty"`
	CopyProperties     bool            `json:"copyProperties,omitempty"`
	EnforcePolicyGate  *bool           `json:"enforcePolicyGate,omitempty" default:"true" doc:"Only administrators can disable the source download policy gate"`
	Properties         []PropertyEntry `json:"properties,omitempty" maxItems:"64" doc:"Properties written on new target assets, overriding copied keys"`
	Comment            string          `json:"comment,omitempty" maxLength:"2048"`
}

type PromoteBuildInput struct {
	BuildInput
	Body PromoteBuildRequest
}

type BuildPromotion struct {
	ID                 string    `json:"id" format:"uuid"`
	BuildID            string    `json:"buildId" format:"uuid"`
	SourceRepositoryID string    `json:"sourceRepositoryId" format:"uuid"`
	TargetRepositoryID string    `json:"targetRepositoryId" format:"uuid"`
	Status             string    `json:"status"`
	Comment            string    `json:"comment,omitempty"`
	PromotedCount      int       `json:"promotedCount"`
	SkippedCount       int       `json:"skippedCount"`
	PromotedBy         *string   `json:"promotedBy,omitempty" format:"uuid"`
	CreatedAt          time.Time `json:"createdAt"`
}

type BlockedPromotionItem struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type PromoteBuildResponse struct {
	Status        string                 `json:"status" enum:"planned,blocked,completed"`
	PromotedPaths []string               `json:"promotedPaths" doc:"Eligible paths in a dry run, or committed paths in a real promotion"`
	SkippedPaths  []string               `json:"skippedPaths" doc:"Paths already holding the recorded content"`
	BlockedItems  []BlockedPromotionItem `json:"blockedItems" doc:"Any blocked item prevents the entire batch from committing"`
	Promotion     *BuildPromotion        `json:"promotion,omitempty"`
}
