package api

type ReportSettingsInput struct {
	ID string `path:"id" format:"uuid"`
}
type TeamReportHome struct {
	TeamID   string `json:"teamId"`
	TeamName string `json:"teamName"`
	Path     string `json:"path,omitempty"`
	Revision int64  `json:"revision"`
}
type ReportSettings struct {
	Revision             int64            `json:"revision"`
	Home                 string           `json:"home,omitempty"`
	UnavailableHome      bool             `json:"unavailableHome"`
	Favorites            []string         `json:"favorites" nullable:"false"`
	UnavailableFavorites int              `json:"unavailableFavorites"`
	Items                []TeamReportHome `json:"items" nullable:"false" doc:"Accessible team homes. Administrators also see cleared revision markers."`
	Total                int              `json:"total"`
}
type SaveReportSettingsRequest struct {
	Revision  int64    `json:"revision" minimum:"0"`
	Home      string   `json:"home,omitempty" doc:"Personal home path. Omit to clear a visible home."`
	Favorites []string `json:"favorites" nullable:"false" maxItems:"20"`
	Prune     bool     `json:"prune,omitempty" doc:"Also discard settings for files no longer visible."`
}
type SaveTeamReportHomeRequest struct {
	TeamID   string `json:"teamId" format:"uuid"`
	Revision int64  `json:"revision" minimum:"0"`
	Path     string `json:"path" doc:"A previewable report, or empty to clear."`
}
