package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerRepositoryRoutes() {
	s.registerRepositoryQuotas()
	s.registerRepositoryOperations()
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listFormats",
		Method:      http.MethodGet,
		Path:        "/api/v1/formats",
		Summary:     "List registered package format drivers",
		Tags:        []string{"Formats"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.FormatList }, error) {
		descs := s.kernel.Formats().Descriptors()
		items := make([]api.FormatDescriptor, 0, len(descs))
		for _, d := range descs {
			items = append(items, api.FormatDescriptor{
				Name:        d.Name,
				DisplayName: d.DisplayName,
				Description: d.Description,
				Capabilities: api.FormatCapabilities{
					Hosted:                d.Capabilities.Hosted,
					Proxy:                 d.Capabilities.Proxy,
					Group:                 d.Capabilities.Group,
					NexusPathCompat:       d.Capabilities.NexusPathCompat,
					HostedDirectoryDelete: d.Capabilities.HostedDirectoryDelete,
					RetentionRecovery:     d.Capabilities.RetentionRecovery,
					HostedHTMLReports:     d.Capabilities.HostedHTMLReports,
				},
			})
		}
		return &struct{ Body api.FormatList }{Body: api.FormatList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listRepositories",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories",
		Summary:     "List visible repositories",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, input *api.ListRepositoriesInput) (*struct{ Body api.RepositoryList }, error) {
		if input.Offset.IsSet && input.Limit == 0 {
			input.Limit = 50
		}
		page, err := s.kernel.ListRepositoryDirectory(ctx, auth.PrincipalFrom(ctx), core.RepositoryDirectoryQuery{
			Format: input.Format, Type: input.Type, Query: input.Query, Access: input.Access,
			Limit: input.Limit, Offset: input.Offset.Value, Sort: input.Sort, Descending: input.Direction == "desc", SkipStats: input.SkipStats,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Repository, 0, len(page.Repositories))
		for _, r := range page.Repositories {
			st, available := page.Stats[r.ID]
			item := mapRepository(s.kernel.BaseURL(), r, st.Assets, st.TotalBytes)
			item.UsageRestricted = !input.SkipStats && !available
			items = append(items, item)
		}
		return &struct{ Body api.RepositoryList }{Body: api.RepositoryList{Items: items, Total: page.Total}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "createRepository",
		Method:        http.MethodPost,
		Path:          "/api/v1/repositories",
		Summary:       "Create a hosted, proxy, or group repository",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Repositories"},
	}, func(ctx context.Context, input *struct{ Body api.CreateRepositoryRequest }) (*struct{ Body api.Repository }, error) {
		var poolID domain.PoolID
		if input.Body.PoolID != "" {
			var err error
			poolID, err = domain.ParsePoolID(input.Body.PoolID)
			if err != nil {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid poolId UUID"))
			}
		}
		memberIDs, err := parseRepoIDs(input.Body.MemberIDs)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		rule, err := parseRuleBinding(&input.Body.RoutingRuleID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if rule != nil && rule.IsZero() {
			rule = nil
		}
		config, err := repositoryFormatConfig(ctx, input.Body.FormatConfig)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		repo, err := s.kernel.CreateRepository(ctx, auth.PrincipalFrom(ctx), core.CreateRepositoryInput{
			RoutingRuleID: rule, ProxyPolicy: domain.ProxyPolicy(*proxyPolicyOrEmpty(input.Body.ProxyPolicy)),
			Name:             input.Body.Name,
			Format:           input.Body.Format,
			Type:             domain.RepoType(input.Body.Type),
			PoolID:           poolID,
			Description:      input.Body.Description,
			AnonymousRead:    input.Body.AnonymousRead,
			Upstream:         mapUpstreamInput(input.Body.Upstream),
			ClearProxyAuth:   input.Body.Upstream != nil && input.Body.Upstream.ClearProxyAuth,
			MemberIDs:        memberIDs,
			QuotaBytes:       input.Body.QuotaBytes,
			WritePolicy:      domain.WritePolicy(input.Body.WritePolicy),
			QuotaWarnPercent: input.Body.QuotaWarnPercent,
			FormatConfig:     config,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.Repository }{Body: mapRepository(s.kernel.BaseURL(), repo, 0, 0)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getRepository",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}",
		Summary:     "Get repository details",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.Repository }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		principal := auth.PrincipalFrom(ctx)
		repo, stats, err := s.kernel.RepositoryDirectoryEntry(ctx, principal, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		repo.AllowedActions = scopedRepositoryActions(principal, repo.AllowedActions)
		if !repositoryActionsPermitDetails(repo.AllowedActions) {
			return nil, toAPIError(ctx, domain.Forbidden("repository read permission required"))
		}
		var count, size int64
		if stats != nil {
			count, size = stats.Assets, stats.TotalBytes
		}
		item := mapRepository(s.kernel.BaseURL(), repo, count, size)
		item.UsageRestricted = stats == nil
		return &struct{ Body api.Repository }{Body: item}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "updateRepository",
		Method:      http.MethodPatch,
		Path:        "/api/v1/repositories/{id}",
		Summary:     "Update repository settings",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.UpdateRepositoryRequest
	}) (*struct{ Body api.Repository }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		var members []domain.RepoID
		if input.Body.MemberIDs != nil {
			members, err = parseRepoIDs(input.Body.MemberIDs)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
		}
		rule, err := parseRuleBinding(input.Body.RoutingRuleID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		config, err := repositoryFormatConfig(ctx, input.Body.FormatConfig)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		repo, err := s.kernel.UpdateRepository(ctx, auth.PrincipalFrom(ctx), core.UpdateRepositoryInput{
			RoutingRuleID: rule, ProxyPolicy: (*domain.ProxyPolicyPatch)(input.Body.ProxyPolicy),
			ID:                       id,
			PreserveProxyURL:         input.Body.Upstream != nil && input.Body.Upstream.ProxyURL == nil,
			PreserveProxyUsername:    input.Body.Upstream != nil && input.Body.Upstream.ProxyUsername == nil,
			Description:              input.Body.Description,
			AnonymousRead:            input.Body.AnonymousRead,
			Online:                   input.Body.Online,
			Upstream:                 mapUpstreamInput(input.Body.Upstream),
			StreamingDownloadEnabled: streamingDownloadInput(input.Body.Upstream),
			FormatConfigPatch:        config,
			ClearProxyAuth:           input.Body.Upstream != nil && input.Body.Upstream.ClearProxyAuth,
			MemberIDs:                members,
			QuotaBytes:               input.Body.QuotaBytes,
			WritePolicy:              input.Body.WritePolicy,
			QuotaWarnPercent:         input.Body.QuotaWarnPercent,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		cnt, bytes, err := s.kernel.Store().RepositoryStats(ctx, repo.ID)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.Repository }{Body: mapRepository(s.kernel.BaseURL(), repo, cnt, bytes)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteRepository",
		Method:        http.MethodDelete,
		Path:          "/api/v1/repositories/{id}",
		Summary:       "Delete a repository",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Repositories"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		if err := s.kernel.DeleteRepository(ctx, auth.PrincipalFrom(ctx), id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getRepositorySnippets",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/snippets",
		Summary:     "Get format-specific client configuration snippets",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.ClientSnippetList }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := s.kernel.Auth().AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead, auth.ResourceScope{RepoDiscoveryOnly: true}); err != nil {
			return nil, toAPIError(ctx, err)
		}
		drv, ok := s.kernel.Formats().Get(repo.Format)
		if !ok {
			return nil, toAPIError(ctx, domain.UnsupportedFormat(repo.Format))
		}
		raw := drv.ClientSnippets(s.kernel.BaseURL(), repo)
		items := make([]api.ClientSnippet, 0, len(raw))
		for _, sn := range raw {
			items = append(items, api.ClientSnippet{
				Title:       sn.Title,
				Language:    sn.Language,
				Description: sn.Description,
				Content:     sn.Content,
			})
		}
		return &struct{ Body api.ClientSnippetList }{Body: api.ClientSnippetList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listRepositoryArtifacts",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/artifacts",
		Summary:     "List logical artifacts in a repository",
		Tags:        []string{"Artifacts"},
	}, func(ctx context.Context, input *struct {
		ID                 string `path:"id" format:"uuid"`
		Query              string `query:"q"`
		GroupBy            string `query:"groupBy" enum:",component" doc:"Return one row per namespace and component name."`
		ComponentName      string `query:"componentName" doc:"List versions for this exact component name."`
		ComponentNamespace string `query:"componentNamespace" doc:"Namespace for componentName, empty for unscoped names."`
		Limit              int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
		Offset             int    `query:"offset" default:"0" minimum:"0"`
	}) (*struct{ Body api.ArtifactList }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		check, err := s.kernel.Auth().RepositoryAccess(ctx, auth.PrincipalFrom(ctx), repo, domain.PermRead)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return nil, toAPIError(ctx, domain.Forbidden("insufficient repository permission"))
		}
		if input.GroupBy != "" && input.ComponentName != "" || input.ComponentNamespace != "" && input.ComponentName == "" {
			return nil, toAPIError(ctx, domain.InvalidInput("component grouping and exact component selection are mutually exclusive"))
		}
		var arts []domain.Artifact
		var total int64
		allow := s.visiblePaths(repo, check)
		if allow != nil || input.ComponentName != "" {
			store, ok := s.kernel.Store().(spi.VisibleArtifactStore)
			if !ok {
				return nil, toAPIError(ctx, domain.InvalidState("component browsing is unavailable"))
			}
			arts, total, err = store.BrowseArtifacts(ctx, id, spi.ArtifactBrowse{
				Query: input.Query, Name: input.ComponentName, Namespace: input.ComponentNamespace,
				Group: input.GroupBy == "component", Allow: allow, Presentation: s.presentation(repo.Format),
				Limit: input.Limit, Offset: input.Offset,
			})
		} else if input.GroupBy == "component" {
			components, ok := s.kernel.Store().(spi.ArtifactComponentStore)
			if !ok {
				return nil, toAPIError(ctx, domain.InvalidState("component browsing is unavailable"))
			}
			arts, total, err = components.ListArtifactComponents(ctx, id, input.Query, input.Limit, input.Offset)
		} else {
			arts, total, err = s.kernel.Store().ListArtifacts(ctx, id, input.Query, input.Limit, input.Offset)
		}
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Artifact, 0, len(arts))
		fileSpecific := s.presentation(repo.Format).FileAttributes
		for _, a := range arts {
			if fileSpecific {
				a.Attributes = nil
			}
			items = append(items, mapArtifact(a))
		}
		return &struct{ Body api.ArtifactList }{Body: api.ArtifactList{Items: items, Total: total}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listRepositoryAssets",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/assets",
		Summary:     "List addressable assets in a repository",
		Tags:        []string{"Artifacts"},
	}, func(ctx context.Context, input *api.ListRepositoryAssetsInput) (*struct{ Body api.AssetList }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		principal := auth.PrincipalFrom(ctx)
		if input.IncludeEvidence && !principal.Authenticated {
			return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
		}
		var artifactID *domain.ArtifactID
		if input.ArtifactID != "" {
			parsed, err := domain.ParseArtifactID(input.ArtifactID)
			if err != nil || parsed.IsZero() {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid artifact id"))
			}
			artifactID = &parsed
		}
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		check, err := s.kernel.Auth().RepositoryAccess(ctx, principal, repo, domain.PermRead)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if !check(auth.ResourceScope{RepoDiscoveryOnly: true}) {
			return nil, toAPIError(ctx, domain.Forbidden("insufficient repository permission"))
		}
		var assets []domain.Asset
		var total int64
		allow := s.visiblePaths(repo, check)
		if input.Order == "version" {
			store, ok := s.kernel.Store().(spi.VersionOrderedAssetStore)
			if !ok {
				return nil, toAPIError(ctx, domain.InvalidState("version-ordered asset list is unavailable"))
			}
			assets, total, err = store.ListAssetsByVersion(ctx, id, spi.AssetBrowse{
				Prefix: input.Prefix, ArtifactID: artifactID, Allow: allow, Presentation: s.presentation(repo.Format),
				Limit: input.Limit, Offset: input.Offset,
			})
		} else {
			assets, total, err = scopedPage(input.Limit, input.Offset, allow == nil, func(limit, offset int) ([]domain.Asset, int64, error) {
				if artifactID != nil {
					return s.kernel.Store().ListAssetsByArtifactPage(ctx, id, *artifactID, input.Prefix, limit, offset)
				}
				return s.kernel.Store().ListAssets(ctx, id, input.Prefix, limit, offset)
			}, func(a domain.Asset) bool { return allow == nil || allow(a.Path) })
		}
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.Asset, 0, len(assets))
		for _, a := range assets {
			items = append(items, s.mapAsset(s.kernel.BaseURL(), repo, a))
		}
		out := api.AssetList{Items: items, Total: total}
		if input.IncludeEvidence {
			out.Evidence, out.EvidenceUnavailable = s.assetEvidenceForPage(ctx, repo.ID, items)
		}
		return &struct{ Body api.AssetList }{Body: out}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "browseRepositoryTree",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/assets/tree",
		Summary:     "Browse immediate children of a repository directory",
		Tags:        []string{"Artifacts"},
	}, s.browseRepositoryTree)

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getRepositoryAssetDetail",
		Method:      http.MethodGet,
		Path:        "/api/v1/repositories/{id}/assets/detail",
		Summary:     "Inspect an asset by repository-relative path",
		Tags:        []string{"Artifacts"},
	}, s.getRepositoryAssetDetail)

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getRepositoryHTMLReport", Method: http.MethodGet,
		Path:    "/api/v1/repositories/{id}/assets/html-report",
		Summary: "Read a static HTML report with active content and external resources removed",
		Tags:    []string{"Artifacts"},
	}, s.getRepositoryHTMLReport)

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteRepositoryAsset",
		Method:        http.MethodDelete,
		Path:          "/api/v1/repositories/{id}/assets",
		Summary:       "Delete an asset by repository-relative path",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Artifacts"},
	}, func(ctx context.Context, input *struct {
		ID             string `path:"id" format:"uuid"`
		Path           string `query:"path" required:"true" minLength:"1"`
		RecoveryDays   int    `query:"recoveryDays" minimum:"0" maximum:"30" doc:"Require the previewed recovery period and expectedSha256. Omit for permanent deletion"`
		ExpectedSHA256 string `query:"expectedSha256" pattern:"^[a-f0-9]{64}$" doc:"Reject a replacement or missing file under the repository write lock"`
	}) (*struct{}, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		repo, err := s.kernel.Store().GetRepository(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		if err := s.kernel.Auth().AuthorizeRepositoryScope(ctx, auth.PrincipalFrom(ctx), repo, domain.PermWrite, s.kernel.AssetScope(repo, input.Path, nil)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		if input.RecoveryDays != 0 && input.ExpectedSHA256 == "" {
			return nil, toAPIError(ctx, domain.InvalidInput("expectedSha256 is required for recovery"))
		}
		if input.ExpectedSHA256 != "" {
			err = s.kernel.DeleteReviewedAsset(ctx, auth.PrincipalFrom(ctx), id, input.Path, input.ExpectedSHA256, input.RecoveryDays)
		} else {
			err = s.kernel.DeleteAsset(ctx, repo, input.Path)
		}
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})
}

func mapRepository(baseURL string, r domain.Repository, assetCount, totalBytes int64) api.Repository {
	memberIDs := make([]string, 0, len(r.MemberIDs))
	for _, id := range r.MemberIDs {
		memberIDs = append(memberIDs, id.String())
	}
	var upstream *api.UpstreamConfigView
	if r.Upstream != nil {
		upstream = &api.UpstreamConfigView{
			StreamingDownloadEnabled: r.Upstream.StreamingDownloadEnabled,
			URL:                      publicConfigURL(r.Upstream.URL),
			ProxyURL:                 publicConfigURL(r.Upstream.ProxyURL),
			ProxyUsername:            r.Upstream.ProxyUsername,
			HasProxyPassword:         r.Upstream.ProxyPassword != "",
			Username:                 r.Upstream.Username,
			HasPassword:              r.Upstream.Password != "",
			HasBearerToken:           r.Upstream.BearerToken != "",
			CacheTTLSeconds:          r.Upstream.CacheTTLSeconds,
			MetadataCacheTTLSec:      r.Upstream.MetadataCacheTTLSec,
			NegativeCacheTTLSec:      r.Upstream.NegativeCacheTTLSec,
			PullThroughPersist:       r.Upstream.PullThroughPersist,
		}
	}
	warn := r.QuotaWarnPercent
	if warn == 0 {
		warn = 80
	}
	status, usage := "unlimited", 0.0
	if r.QuotaBytes > 0 {
		usage = 100 * float64(totalBytes) / float64(r.QuotaBytes)
		switch {
		case totalBytes > r.QuotaBytes:
			status = "exceeded"
		case usage >= float64(warn):
			status = "warning"
		default:
			status = "ok"
		}
	}

	var rule string
	var policy *api.ProxyPolicy
	if r.RoutingRuleID != nil {
		rule = r.RoutingRuleID.String()
	}
	if r.Type == domain.RepoTypeProxy {
		p := api.ProxyPolicy(r.ProxyPolicy)
		policy = &p
	}
	return api.Repository{AllowedActions: r.AllowedActions, RoutingRuleID: rule, ProxyPolicy: policy,
		FormatConfig:      repositoryFormatConfigView(r.FormatConfig),
		ID:                r.ID.String(),
		Name:              r.Name,
		Format:            r.Format,
		Type:              string(r.Type),
		PoolID:            r.PoolID.String(),
		Description:       r.Description,
		AnonymousRead:     r.AnonymousRead,
		Online:            r.Online,
		EndpointURL:       baseURL + "/repository/" + r.Name + "/",
		Upstream:          upstream,
		MemberIDs:         memberIDs,
		AssetCount:        assetCount,
		TotalBytes:        totalBytes,
		QuotaBytes:        r.QuotaBytes,
		WritePolicy:       string(r.WritePolicy.Default()),
		QuotaWarnPercent:  warn,
		QuotaStatus:       status,
		QuotaUsagePercent: usage,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
	}
}

func mapUpstreamInput(in *api.UpstreamConfigInput) *domain.UpstreamConfig {
	if in == nil {
		return nil
	}
	out := &domain.UpstreamConfig{
		StreamingDownloadEnabled: in.StreamingDownloadEnabled != nil && *in.StreamingDownloadEnabled,
		ProxyPassword:            in.ProxyPassword,
		URL:                      in.URL,
		Username:                 in.Username,
		Password:                 in.Password,
		BearerToken:              in.BearerToken,
		CacheTTLSeconds:          in.CacheTTLSeconds,
		MetadataCacheTTLSec:      in.MetadataCacheTTLSec,
		NegativeCacheTTLSec:      in.NegativeCacheTTLSec,
		PullThroughPersist:       in.PullThroughPersist,
	}
	if in.ProxyURL != nil {
		out.ProxyURL = *in.ProxyURL
	}
	if in.ProxyUsername != nil {
		out.ProxyUsername = *in.ProxyUsername
	}
	return out
}

func streamingDownloadInput(in *api.UpstreamConfigInput) *bool {
	if in == nil {
		return nil
	}
	return in.StreamingDownloadEnabled
}

func parseRepoIDs(raw []string) ([]domain.RepoID, error) {
	if raw == nil {
		return nil, nil
	}
	out := make([]domain.RepoID, 0, len(raw))
	for _, s := range raw {
		id, err := domain.ParseRepoID(s)
		if err != nil {
			return nil, domain.InvalidInput("invalid member repository id: " + s)
		}
		out = append(out, id)
	}
	return out, nil
}

func (s *Server) registerRepositoryQuotas() {
	huma.Register(s.humaAPI, huma.Operation{OperationID: "setRepositoryQuotas", Method: http.MethodPut, Path: "/api/v1/repository-quotas", Summary: "Set quotas on reviewed hosted or proxy repositories atomically (admin only)", Tags: []string{"Repositories"}, DefaultStatus: http.StatusNoContent}, func(ctx context.Context, in *struct {
		Body api.SetRepositoryQuotasRequest
	}) (*struct{}, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		store, ok := s.kernel.Store().(spi.RepositoryQuotaStore)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("repository quotas unavailable"))
		}
		change := domain.RepositoryQuotas{Bytes: in.Body.QuotaBytes, WarnPercent: in.Body.QuotaWarnPercent}
		seen := make(map[domain.RepoID]bool)
		for _, target := range in.Body.Targets {
			id, err := domain.ParseRepoID(target.RepoID)
			if err != nil || id.IsZero() || seen[id] || target.ExpectedUpdatedAt.IsZero() {
				return nil, toAPIError(ctx, domain.InvalidInput("provide distinct repositories and their current versions"))
			}
			seen[id] = true
			change.Targets = append(change.Targets, domain.RepositoryQuotaTarget{RepoID: id, ExpectedUpdatedAt: target.ExpectedUpdatedAt})
		}
		if err := store.SetRepositoryQuotas(ctx, change); err != nil {
			return nil, toAPIError(ctx, err)
		}
		s.recordPrincipalAudit(ctx, "repository.quotas", "repository", "batch", "success", in.Body)
		return &struct{}{}, nil
	})
}
