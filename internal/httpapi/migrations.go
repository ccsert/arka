package httpapi

import (
	"context"
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerSystemRoutes() {
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getLiveness",
		Method:      http.MethodGet,
		Path:        livenessPath,
		Summary:     "Check process liveness without consulting dependencies",
		Tags:        []string{"System"},
	}, func(_ context.Context, _ *struct{}) (*struct{ Body api.HealthResponse }, error) {
		return &struct{ Body api.HealthResponse }{
			Body: api.HealthResponse{Status: "ok", Version: s.version},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getHealth",
		Method:      http.MethodGet,
		Path:        "/api/v1/health",
		Summary:     "Check server and PostgreSQL readiness",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.HealthResponse }, error) {
		if err := s.kernel.Store().Health(ctx); err != nil {
			return nil, toAPIError(ctx, domain.StorageError("database unhealthy", err))
		}
		return &struct{ Body api.HealthResponse }{
			Body: api.HealthResponse{Status: "ok", Version: s.version},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getOverview",
		Method:      http.MethodGet,
		Path:        "/api/v1/overview",
		Summary:     "Get registry metrics for administrators or readable asset metrics for members",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.OverviewStats }, error) {
		p := auth.PrincipalFrom(ctx)
		if !p.Authenticated {
			return nil, toAPIError(ctx, domain.Unauthorized("authentication required"))
		}
		st, err := s.kernel.OverviewStats(ctx, p)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.OverviewStats }{
			Body: api.OverviewStats{
				Scoped:       auth.RequireAdmin(p) != nil || !p.PublishRepoID.IsZero(),
				Repositories: st.Repositories,
				Artifacts:    st.Artifacts,
				Assets:       st.Assets,
				UniqueBlobs:  st.UniqueBlobs,
				TotalBytes:   st.TotalBytes,
			},
		}, nil
	})

	s.registerAuditRoutes()

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getObservabilityStatus",
		Method:      http.MethodGet,
		Path:        "/api/v1/observability/status",
		Summary:     "Get live runtime telemetry, proxy cache counters, and offload status (admin only)",
		Tags:        []string{"System"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.ObservabilityStatus }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		summary := s.kernel.Metrics().Summary()
		presignCfg := s.kernel.PresignConfig()
		tracingEnabled := s.kernel.Tracer() != nil && s.kernel.Tracer().Enabled()
		var path string
		authMode := "none"
		if s.metricsMode != metricsModeDisabled {
			path = metricsPath
			if s.metricsAuthToken != "" {
				authMode = "bearer"
				if s.metricsMode == metricsModeMain {
					authMode = "bearer_or_admin"
				}
			}
		}
		return &struct{ Body api.ObservabilityStatus }{
			Body: api.ObservabilityStatus{
				MetricsEnabled:         s.metricsMode != metricsModeDisabled,
				MetricsPath:            path,
				MetricsMode:            s.metricsMode,
				MetricsAuthMode:        authMode,
				TracingEnabled:         tracingEnabled,
				PresignRedirectEnabled: presignCfg.Enabled,
				PresignTTLSeconds:      int64(presignCfg.TTL.Seconds()),
				PresignMinBytes:        presignCfg.MinBytes,
				HTTPRequestsTotal:      summary.HTTPRequestsTotal,
				ProxyCacheHits:         summary.ProxyCacheHits,
				ProxyCacheMisses:       summary.ProxyCacheMisses,
				ProxyRevalidated:       summary.ProxyRevalidated,
				ProxyNegativeHits:      summary.ProxyNegativeHits,
				PresignRedirects:       summary.PresignRedirects,
				RangeRequests:          summary.RangeRequests,
				NotModifiedCount:       summary.NotModifiedCount,
				BlobStoreErrors:        summary.BlobStoreErrors,
				GCReclaimedBytes:       summary.GCReclaimedBytes,
				GCDeletedBlobs:         summary.GCDeletedBlobs,
			},
		}, nil
	})
}

func (s *Server) registerMigrationRoutes() {
	s.registerMigrationCutoverRoutes()
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listMigrationDrivers",
		Method:      http.MethodGet,
		Path:        "/api/v1/migrations/drivers",
		Summary:     "List registered migration source drivers",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.MigrationDriverList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.MigrationDriver, 0)
		if registry := s.kernel.MigrationDrivers(); registry != nil {
			for _, name := range registry.Drivers() {
				driver, _ := registry.Get(name)
				items = append(items, api.MigrationDriver{Driver: name, DisplayName: driver.DisplayName()})
			}
		}
		return &struct{ Body api.MigrationDriverList }{Body: api.MigrationDriverList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "preflightMigrationSource",
		Method:      http.MethodPost,
		Path:        "/api/v1/migrations/sources/{id}/preflight",
		Summary:     "Check source connectivity, repository topology and security API readability",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct {
		Body api.MigrationPreflightResponse
	}, error) {
		id, err := domain.ParseMigrationSourceID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration source id"))
		}
		report, err := s.kernel.PreflightMigrationSource(ctx, auth.PrincipalFrom(ctx), id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		warnings := report.Warnings
		if warnings == nil {
			warnings = []string{}
		}
		return &struct {
			Body api.MigrationPreflightResponse
		}{Body: api.MigrationPreflightResponse{
			Reachable: report.Reachable, Server: report.Server, Version: report.Version,
			RepositoriesReadable: report.RepositoriesReadable, RepositorySettingsReadable: report.RepositorySettingsReadable,
			SecurityAPIReadable: report.SecurityAPIReadable, HostedCount: report.HostedCount, ProxyCount: report.ProxyCount,
			GroupCount: report.GroupCount, OtherTypeCount: report.OtherTypeCount, SupportedCount: report.SupportedCount,
			UnsupportedCount: report.UnsupportedCount, Warnings: warnings,
		}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "verifyMigrationParity",
		Method:      http.MethodPost,
		Path:        "/api/v1/migrations/sources/{id}/verify",
		Summary:     "Verify inventory and optional live byte parity before cutover",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.VerifyMigrationRequest
	}) (*struct{ Body api.VerifyMigrationResponse }, error) {
		sourceID, err := domain.ParseMigrationSourceID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration source id"))
		}
		targetID, err := domain.ParseRepoID(input.Body.TargetRepoID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid targetRepoId"))
		}
		result, err := s.kernel.VerifyMigrationParity(ctx, auth.PrincipalFrom(ctx), sourceID, core.VerifyMigrationInput{
			SourceRepoName: input.Body.SourceRepoName, TargetRepoID: targetID,
			ShadowReadSample: input.Body.ShadowReadSample, MaxDiffItems: input.Body.MaxDiffItems,
			AllowExtraInArka: input.Body.AllowExtraInArka,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.VerifyMigrationResponse }{Body: mapMigrationVerification(result)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listMigrationSources",
		Method:      http.MethodGet,
		Path:        "/api/v1/migrations/sources",
		Summary:     "List configured external migration sources (e.g. Nexus 3)",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, _ *struct{}) (*struct{ Body api.MigrationSourceList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		sources, err := s.kernel.Store().ListMigrationSources(ctx)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.MigrationSource, 0, len(sources))
		for _, src := range sources {
			items = append(items, mapMigrationSource(src))
		}
		return &struct{ Body api.MigrationSourceList }{Body: api.MigrationSourceList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "createMigrationSource",
		Method:        http.MethodPost,
		Path:          "/api/v1/migrations/sources",
		Summary:       "Register an external migration source (e.g. Nexus 3)",
		DefaultStatus: http.StatusCreated,
		Tags:          []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		Body api.CreateMigrationSourceRequest
	}) (*struct{ Body api.MigrationSource }, error) {
		src, err := s.kernel.CreateMigrationSource(ctx, auth.PrincipalFrom(ctx), core.CreateMigrationSourceInput{
			Name:        input.Body.Name,
			Driver:      input.Body.Driver,
			BaseURL:     input.Body.BaseURL,
			Username:    input.Body.Username,
			Password:    input.Body.Password,
			BearerToken: input.Body.BearerToken,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.MigrationSource }{Body: mapMigrationSource(src)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "deleteMigrationSource",
		Method:        http.MethodDelete,
		Path:          "/api/v1/migrations/sources/{id}",
		Summary:       "Delete a migration source",
		DefaultStatus: http.StatusNoContent,
		Tags:          []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{}, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseMigrationSourceID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration source id"))
		}
		if err := s.kernel.Store().DeleteMigrationSource(ctx, id); err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{}{}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "testMigrationSource",
		Method:      http.MethodPost,
		Path:        "/api/v1/migrations/sources/{id}/test",
		Summary:     "Test connectivity and credentials against a migration source",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.MigrationTestResponse }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseMigrationSourceID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration source id"))
		}
		src, err := s.kernel.Store().GetMigrationSource(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		drv, ok := s.kernel.MigrationDrivers().Get(src.Driver)
		if !ok {
			return nil, toAPIError(ctx, domain.InvalidState("migration driver unavailable"))
		}
		if err := drv.TestConnection(ctx, src); err != nil {
			return &struct{ Body api.MigrationTestResponse }{
				Body: api.MigrationTestResponse{OK: false, Message: err.Error()},
			}, nil
		}
		return &struct{ Body api.MigrationTestResponse }{
			Body: api.MigrationTestResponse{OK: true, Message: "connection succeeded"},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "discoverMigrationSourceRepositories",
		Method:      http.MethodGet,
		Path:        "/api/v1/migrations/sources/{id}/repositories",
		Summary:     "Discover repositories on an external migration source",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.RemoteRepositoryList }, error) {
		id, err := domain.ParseMigrationSourceID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration source id"))
		}
		repos, err := s.kernel.DiscoverMigrationSource(ctx, auth.PrincipalFrom(ctx), id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.RemoteRepository, 0, len(repos))
		for _, r := range repos {
			items = append(items, api.RemoteRepository{
				Name:        r.Name,
				Format:      r.Format,
				RawFormat:   r.RawFormat,
				Type:        r.Type,
				URL:         r.URL,
				Online:      r.Online,
				Public:      r.Public,
				Supported:   r.Supported,
				Unsupported: r.Unsupported,
			})
		}
		return &struct{ Body api.RemoteRepositoryList }{Body: api.RemoteRepositoryList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listMigrationJobs",
		Method:      http.MethodGet,
		Path:        "/api/v1/migrations/jobs",
		Summary:     "List recent migration jobs",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		Limit int `query:"limit" default:"50" minimum:"1" maximum:"200"`
	}) (*struct{ Body api.MigrationJobList }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		jobs, err := s.kernel.Store().ListMigrationJobs(ctx, input.Limit)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.MigrationJob, 0, len(jobs))
		for _, j := range jobs {
			items = append(items, mapMigrationJob(j))
		}
		return &struct{ Body api.MigrationJobList }{Body: api.MigrationJobList{Items: items, Total: len(items)}}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "startMigrationJob",
		Method:        http.MethodPost,
		Path:          "/api/v1/migrations/jobs",
		Summary:       "Start a checksum-verified migration job from a source repository",
		DefaultStatus: http.StatusAccepted,
		Tags:          []string{"Migrations"},
	}, func(ctx context.Context, input *struct{ Body api.StartMigrationJobRequest }) (*struct{ Body api.MigrationJob }, error) {
		srcID, err := domain.ParseMigrationSourceID(input.Body.SourceID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid sourceId"))
		}
		targetID, err := domain.ParseRepoID(input.Body.TargetRepoID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid targetRepoId"))
		}
		job, err := s.kernel.StartMigrationJob(ctx, auth.PrincipalFrom(ctx), core.StartMigrationJobInput{
			SourceID:       srcID,
			SourceRepoName: input.Body.SourceRepoName,
			TargetRepoID:   targetID,
			DryRun:         input.Body.DryRun,
			Cutover:        input.Body.Cutover,
			Since:          input.Body.Since,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.MigrationJob }{Body: mapMigrationJob(job)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getMigrationJob",
		Method:      http.MethodGet,
		Path:        "/api/v1/migrations/jobs/{id}",
		Summary:     "Get migration job status and progress",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.MigrationJob }, error) {
		if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
			return nil, toAPIError(ctx, err)
		}
		id, err := domain.ParseMigrationJobID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration job id"))
		}
		job, err := s.kernel.Store().GetMigrationJob(ctx, id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.MigrationJob }{Body: mapMigrationJob(job)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "provisionFromMigrationSource",
		Method:      http.MethodPost,
		Path:        "/api/v1/migrations/sources/{id}/provision",
		Summary:     "Batch-provision hosted or pull-through proxy repositories from a Nexus 3 source",
		Tags:        []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID   string `path:"id" format:"uuid"`
		Body api.ProvisionFromSourceRequest
	}) (*struct {
		Body api.ProvisionFromSourceResponse
	}, error) {
		id, err := domain.ParseMigrationSourceID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration source id"))
		}
		res, err := s.kernel.ProvisionFromMigrationSource(ctx, auth.PrincipalFrom(ctx), core.ProvisionFromSourceInput{
			SourceID:        id,
			Mode:            input.Body.Mode,
			RepoNames:       input.Body.RepoNames,
			NamePrefix:      input.Body.NamePrefix,
			AnonymousRead:   input.Body.AnonymousRead,
			CacheTTLSeconds: input.Body.CacheTTLSeconds,
			DryRun:          input.Body.DryRun,
		})
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		items := make([]api.ProvisionedRepository, 0, len(res.Items))
		for _, it := range res.Items {
			repoID := ""
			if !it.RepoID.IsZero() {
				repoID = it.RepoID.String()
			}
			items = append(items, api.ProvisionedRepository{
				SourceRepoName: it.SourceRepoName,
				TargetRepoName: it.TargetRepoName,
				Format:         it.Format,
				RawFormat:      it.RawFormat,
				RepoType:       string(it.RepoType),
				UpstreamURL:    it.UpstreamURL,
				Outcome:        it.Outcome,
				RepoID:         repoID,
				Reason:         it.Reason,
			})
		}
		return &struct {
			Body api.ProvisionFromSourceResponse
		}{
			Body: api.ProvisionFromSourceResponse{
				SourceID:    res.SourceID.String(),
				SourceName:  res.SourceName,
				Mode:        res.Mode,
				DryRun:      res.DryRun,
				Created:     res.Created,
				Planned:     res.Planned,
				Skipped:     res.Skipped,
				Unsupported: res.Unsupported,
				Failed:      res.Failed,
				Items:       items,
			},
		}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID:   "resumeMigrationJob",
		Method:        http.MethodPost,
		Path:          "/api/v1/migrations/jobs/{id}/resume",
		Summary:       "Resume a failed or canceled migration job from its saved continuation token",
		DefaultStatus: http.StatusAccepted,
		Tags:          []string{"Migrations"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.MigrationJob }, error) {
		id, err := domain.ParseMigrationJobID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid migration job id"))
		}
		job, err := s.kernel.ResumeMigrationJob(ctx, auth.PrincipalFrom(ctx), id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.MigrationJob }{Body: mapMigrationJob(job)}, nil
	})

	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "promoteRepository",
		Method:      http.MethodPost,
		Path:        "/api/v1/repositories/{id}/promote",
		Summary:     "Atomically promote a pull-through proxy repository to a standalone hosted repository",
		Tags:        []string{"Repositories"},
	}, func(ctx context.Context, input *struct {
		ID string `path:"id" format:"uuid"`
	}) (*struct{ Body api.Repository }, error) {
		id, err := domain.ParseRepoID(input.ID)
		if err != nil {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		repo, err := s.kernel.PromoteProxyToHosted(ctx, auth.PrincipalFrom(ctx), id)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		cnt, bytes, _ := s.kernel.Store().RepositoryStats(ctx, repo.ID)
		return &struct{ Body api.Repository }{Body: mapRepository(s.kernel.BaseURL(), repo, cnt, bytes)}, nil
	})
}

func mapMigrationSource(src domain.MigrationSource) api.MigrationSource {
	return api.MigrationSource{
		ID:             src.ID.String(),
		Name:           src.Name,
		Driver:         src.Driver,
		BaseURL:        publicConfigURL(src.BaseURL),
		Username:       src.Username,
		HasPassword:    src.Password != "",
		HasBearerToken: src.BearerToken != "",
		CreatedAt:      src.CreatedAt,
		UpdatedAt:      src.UpdatedAt,
	}
}

func mapMigrationJob(j domain.MigrationJob) api.MigrationJob {
	return api.MigrationJob{
		ID:               j.ID.String(),
		SourceID:         j.SourceID.String(),
		SourceRepoName:   j.SourceRepoName,
		TargetRepoID:     j.TargetRepoID.String(),
		Status:           string(j.Status),
		DryRun:           j.DryRun,
		TotalDiscovered:  j.TotalDiscovered,
		ImportedCount:    j.ImportedCount,
		SkippedCount:     j.SkippedCount,
		FailedCount:      j.FailedCount,
		BytesTransferred: j.BytesTransferred,
		LastError:        j.LastError,
		StartedAt:        j.StartedAt,
		CompletedAt:      j.CompletedAt,
		CreatedAt:        j.CreatedAt,
		UpdatedAt:        j.UpdatedAt,
	}
}

func mapMigrationVerification(result core.VerifyMigrationResult) api.VerifyMigrationResponse {
	mismatches := make([]api.MigrationChecksumMismatch, 0, len(result.ChecksumMismatches))
	for _, entry := range result.ChecksumMismatches {
		mismatches = append(mismatches, api.MigrationChecksumMismatch(entry))
	}
	failures := make([]api.ShadowReadFailure, 0, len(result.ShadowReadFailures))
	for _, entry := range result.ShadowReadFailures {
		failures = append(failures, api.ShadowReadFailure(entry))
	}
	blockers := make([]api.MigrationParityBlocker, 0, len(result.Blockers))
	for _, entry := range result.Blockers {
		blockers = append(blockers, api.MigrationParityBlocker{
			Code: string(entry.Code), Count: entry.Count, Path: entry.Path, Detail: entry.Detail,
		})
	}
	return api.VerifyMigrationResponse{
		SourceID: result.SourceID.String(), SourceName: result.SourceName, SourceRepoName: result.SourceRepoName,
		TargetRepoID: result.TargetRepoID.String(), TargetRepoName: result.TargetRepoName, Format: result.Format,
		ReadyForCutover: result.ReadyForCutover, Blockers: blockers, ByteVerifiedCount: result.ByteVerifiedCount,
		TotalRemote: result.TotalRemote, TotalLocal: result.TotalLocal, Matched: result.Matched,
		MissingCount: result.MissingCount, MissingSample: result.MissingSample,
		SkippedGeneratedCount: result.SkippedGeneratedCount,
		ChecksumMismatchCount: result.ChecksumMismatchCount, ChecksumMismatches: mismatches,
		ExtraInArkaCount: result.ExtraInArkaCount, ExtraSample: result.ExtraSample,
		ShadowReadChecked: result.ShadowReadChecked, ShadowReadPassed: result.ShadowReadPassed,
		ShadowReadFailed: result.ShadowReadFailed, ShadowReadFailures: failures,
		DurationMs: result.DurationMs, VerifiedAt: result.VerifiedAt,
	}
}
