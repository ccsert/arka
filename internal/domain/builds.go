package domain

import "time"

type Build struct {
	ID                        BuildID
	Name, Number, Status      string
	VCSURL, VCSRevision       string
	VCSBranch, CIURL          string
	StartedAt                 *time.Time
	CreatedBy                 *UserID
	CreatedAt                 time.Time
	ArtifactCount             int
	RepositoryDependencyCount int
	Artifacts                 []BuildArtifact
	Dependencies              []BuildDependency
	Properties                []PropertyEntry
	Promotions                []BuildPromotion
}

type BuildArtifact struct {
	RepositoryID             RepoID
	AssetID                  *AssetID
	Path, SHA256, ModuleName string
	SizeBytes                int64
}

type BuildDependency struct {
	RepositoryID                    *RepoID
	Path, SHA256, Scope, ModuleName string
}

type BuildPromotion struct {
	ID                                     BuildPromotionID
	BuildID                                BuildID
	SourceRepositoryID, TargetRepositoryID RepoID
	Status, Comment                        string
	PromotedCount, SkippedCount            int
	PromotedBy                             *UserID
	CreatedAt                              time.Time
}

type BuildFilter struct {
	Name       string
	Properties []PropertyEntry
}

type BuildPosition struct {
	CreatedAt time.Time
	ID        BuildID
}
