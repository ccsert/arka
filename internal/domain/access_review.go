package domain

import "time"

type AccessFinding struct {
	SelectorID                                  *SelectorID
	GrantID                                     *GrantID
	UserID                                      *UserID
	TeamID                                      *TeamID
	RepoID                                      *RepoID
	Subject, RepoName, Prefix, Selector, Reason string
	Permission                                  Permission
	LastActivity                                *time.Time
}

type ReportSettings struct {
	Revision  int64
	Home      string
	Favorites []string
	Teams     []TeamHome
}
type TeamHome struct {
	TeamID     TeamID
	Name, Path string
	Revision   int64
}
