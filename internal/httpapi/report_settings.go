package httpapi

import (
	"context"
	"net/http"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/htmlview"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type reportSettingsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         api.ReportSettings
}

func (s *Server) registerReportSettings() {
	const base = "/api/v1/repositories/{id}/report-settings"
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getReportSettings", Method: http.MethodGet, Path: base, Tags: []string{"Artifacts"}, Summary: "Get personal bookmarks and readable team report homes"}, func(ctx context.Context, in *api.ReportSettingsInput) (*reportSettingsOutput, error) {
		info, err := s.reportSettings(ctx, in.ID, nil)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.ReportSettings{Revision: info.prefs.Revision, Favorites: []string{}, Items: []api.TeamReportHome{}}
		if info.visible(info.prefs.Home, true) {
			out.Home = info.prefs.Home
		} else {
			out.UnavailableHome = info.prefs.Home != ""
		}
		for _, p := range info.prefs.Favorites {
			if info.visible(p, false) {
				out.Favorites = append(out.Favorites, p)
			} else {
				out.UnavailableFavorites++
			}
		}
		for _, h := range info.prefs.Teams {
			if !info.visible(h.Path, true) {
				if !info.admin {
					continue
				}
				h.Path = ""
			}
			out.Items = append(out.Items, api.TeamReportHome{TeamID: h.TeamID.String(), TeamName: h.Name, Revision: h.Revision, Path: h.Path})
		}
		out.Total = len(out.Items)
		return &reportSettingsOutput{"private, no-store", out}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "saveReportSettings", Method: http.MethodPut, Path: base, Tags: []string{"Artifacts"}, Summary: "Replace visible personal report settings with a revision check", DefaultStatus: http.StatusNoContent}, func(ctx context.Context, in *struct {
		api.ReportSettingsInput
		Body api.SaveReportSettingsRequest
	}) (*struct{}, error) {
		body := in.Body
		info, err := s.reportSettings(ctx, in.ID, append([]string{body.Home}, body.Favorites...))
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if body.Revision != info.prefs.Revision {
			return nil, toAPIError(ctx, domain.Conflict("report settings changed; refresh before editing"))
		}
		if body.Home != "" && !info.visible(body.Home, true) {
			return nil, toAPIError(ctx, domain.InvalidInput("report home unavailable"))
		}
		seen := make(map[string]bool)
		for _, p := range body.Favorites {
			if seen[p] || !info.visible(p, false) {
				return nil, toAPIError(ctx, domain.InvalidInput("use distinct accessible reports"))
			}
			seen[p] = true
		}
		// Never discard hidden paths as a side effect of an unrelated edit.
		if !body.Prune {
			if body.Home == "" && !info.visible(info.prefs.Home, true) {
				body.Home = info.prefs.Home
			}
			for _, p := range info.prefs.Favorites {
				if !info.visible(p, false) {
					body.Favorites = append(body.Favorites, p)
				}
			}
		}
		if len(body.Favorites) > 20 {
			return nil, toAPIError(ctx, domain.InvalidInput("remove unavailable favorites to free space"))
		}
		prefs := domain.ReportSettings{Revision: body.Revision, Home: body.Home, Favorites: body.Favorites}
		if err := info.store.SaveReportSettings(ctx, info.repoID, auth.PrincipalFrom(ctx).UserID, prefs); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return nil, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "saveTeamReportHome", Method: http.MethodPut, Path: base + "/team", Tags: []string{"Artifacts"}, Summary: "Assign or clear a team report home without granting access (admin only)", DefaultStatus: http.StatusNoContent}, func(ctx context.Context, in *struct {
		api.ReportSettingsInput
		Body api.SaveTeamReportHomeRequest
	}) (*struct{}, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		team, err := domain.ParseTeamID(in.Body.TeamID)
		if err != nil || team.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid team id"))
		}
		info, err := s.reportSettings(ctx, in.ID, []string{in.Body.Path})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if in.Body.Path != "" && !info.visible(in.Body.Path, true) {
			return nil, toAPIError(ctx, domain.InvalidInput("report home unavailable"))
		}
		change := domain.TeamHome{TeamID: team, Revision: in.Body.Revision, Path: in.Body.Path}
		if err := info.store.SaveTeamHome(ctx, info.repoID, change); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "repository.team_report_home", "repository", in.ID, "success", struct {
			TeamID  string `json:"teamId"`
			Cleared bool   `json:"cleared"`
		}{team.String(), change.Path == ""})
		return nil, nil
	})
}

type reportAccess struct {
	store  spi.ReportSettingsStore
	prefs  domain.ReportSettings
	repoID domain.RepoID
	admin  bool
	sizes  map[string]int64
}

func (i reportAccess) visible(name string, preview bool) bool {
	size, ok := i.sizes[name]
	return ok && (!preview || size <= htmlview.MaxBytes)
}

// Read metadata only. Opening a report still requires htmlview.Read and its
// per-request download policy. Never send hidden paths back to a browser.
func (s *Server) reportSettings(ctx context.Context, raw string, extra []string) (reportAccess, error) {
	var info reportAccess
	p := auth.PrincipalFrom(ctx)
	if !p.Authenticated || p.UserID.IsZero() || !p.PublishRepoID.IsZero() {
		return info, domain.Forbidden("signed-in account required")
	}
	id, err := domain.ParseRepoID(raw)
	if err != nil || id.IsZero() {
		return info, domain.InvalidInput("invalid repository id")
	}
	store, ok := s.kernel.Store().(spi.ReportSettingsStore)
	if !ok {
		return info, domain.InvalidState("report settings unavailable")
	}
	// Resolve membership, path grants, preferences and file metadata at one
	// consistent point even when permissions are being edited concurrently.
	err = store.WithReadSnapshot(ctx, func(ctx context.Context) error {
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return err
		}
		check, err := s.kernel.Auth().RepositoryAccess(ctx, p, repo, domain.PermRead)
		if err != nil {
			return err
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return domain.Forbidden("repository read required")
		}
		if !htmlview.Supported(s.kernel, repo) {
			return domain.InvalidInput("reports unavailable")
		}
		info.store, info.repoID, info.admin = store, id, auth.RequireAdmin(p) == nil
		info.prefs, err = store.ReportSettings(ctx, id, p.UserID, info.admin)
		if err != nil {
			return err
		}
		candidates := append(extra, info.prefs.Home)
		candidates = append(candidates, info.prefs.Favorites...)
		for _, t := range info.prefs.Teams {
			candidates = append(candidates, t.Path)
		}
		var allowed []string
		for _, name := range candidates {
			if htmlview.IsReport(name) && auth.ValidResourcePath(name) && path.Clean(name) == name && !strings.HasPrefix(name, "/") && check(s.kernel.AssetScope(repo, name, nil)) {
				allowed = append(allowed, name)
			}
		}
		info.sizes, err = store.ReportSizes(ctx, id, allowed)
		return err
	})
	return info, err
}
