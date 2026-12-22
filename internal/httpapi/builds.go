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

type buildDetailOutput struct{ Body api.BuildDetail }
type buildListOutput struct{ Body api.BuildList }
type promoteBuildOutput struct{ Body api.PromoteBuildResponse }

func (s *Server) registerBuildRoutes() {
	const path = "/api/v1/builds"
	tags := []string{"Builds"}
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "createBuild", Method: http.MethodPost, Path: path, DefaultStatus: http.StatusCreated, Summary: "Record a build", Tags: tags,
	}, s.createBuild)
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "listBuilds", Method: http.MethodGet, Path: path, Summary: "List authorized builds", Tags: tags,
		Middlewares: huma.Middlewares{checkEmptyPropertyQuery},
	}, s.listBuilds)
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "getBuild", Method: http.MethodGet, Path: path + "/{id}", Summary: "Get build lineage and promotion history", Tags: tags,
	}, s.getBuild)
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "deleteBuild", Method: http.MethodDelete, Path: path + "/{id}", Summary: "Delete build information", Tags: tags,
	}, s.deleteBuild)
	huma.Register(s.humaAPI, huma.Operation{
		OperationID: "promoteBuild", Method: http.MethodPost, Path: path + "/{id}/promote", Summary: "Plan or commit an immutable build promotion", Tags: tags,
	}, s.promoteBuild)
}

func parseBuildRepoID(raw string) (domain.RepoID, error) {
	id, err := domain.ParseRepoID(raw)
	if err != nil || id.IsZero() {
		return id, domain.InvalidInput("invalid repository ID")
	}
	return id, nil
}

func parseBuildID(raw string) (domain.BuildID, error) {
	id, err := domain.ParseBuildID(raw)
	if err != nil || id.IsZero() {
		return id, domain.InvalidInput("invalid build ID")
	}
	return id, nil
}

func (s *Server) createBuild(ctx context.Context, in *api.CreateBuildInput) (*buildDetailOutput, error) {
	b, err := inputBuild(in.Body)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	saved, err := s.kernel.CreateBuild(ctx, auth.PrincipalFrom(ctx), b)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &buildDetailOutput{Body: mapBuild(saved)}, nil
}

func (s *Server) listBuilds(ctx context.Context, in *api.ListBuildsInput) (*buildListOutput, error) {
	entries, err := parsePropertyQuery(ctx, in.Property)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	items, total, err := s.kernel.ListBuilds(ctx, auth.PrincipalFrom(ctx), domain.BuildFilter{Name: in.Name, Properties: entries}, in.Limit, in.Offset)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	out := api.BuildList{Items: make([]api.BuildSummary, 0, len(items)), Total: total}
	for _, b := range items {
		out.Items = append(out.Items, mapBuildSummary(b))
	}
	return &buildListOutput{Body: out}, nil
}

func (s *Server) getBuild(ctx context.Context, in *api.BuildInput) (*buildDetailOutput, error) {
	id, err := parseBuildID(in.ID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	b, actions, err := s.kernel.GetBuildWithActions(ctx, auth.PrincipalFrom(ctx), id)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	out := mapBuild(b)
	out.CanDelete = actions.CanDelete
	for _, g := range actions.Targets {
		pair := api.BuildPromotionTargets{SourceRepositoryID: g.Source.String()}
		for _, target := range g.Targets {
			pair.TargetRepositoryIDs = append(pair.TargetRepositoryIDs, target.String())
		}
		out.PromotionTargets = append(out.PromotionTargets, pair)
	}
	return &buildDetailOutput{Body: out}, nil
}

func (s *Server) deleteBuild(ctx context.Context, in *api.BuildInput) (*struct{}, error) {
	id, err := parseBuildID(in.ID)
	if err == nil {
		err = s.kernel.DeleteBuild(ctx, auth.PrincipalFrom(ctx), id)
	}
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return nil, nil
}

func (s *Server) promoteBuild(ctx context.Context, in *api.PromoteBuildInput) (*promoteBuildOutput, error) {
	id, err := parseBuildID(in.ID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	req := in.Body
	source, err := parseBuildRepoID(req.SourceRepositoryID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	target, err := parseBuildRepoID(req.TargetRepositoryID)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	got, err := s.kernel.PromoteBuild(ctx, auth.PrincipalFrom(ctx), id, core.PromoteBuildRequest{
		Source: source, Target: target, DryRun: req.DryRun, CopyProperties: req.CopyProperties,
		SkipPolicyGate: req.EnforcePolicyGate != nil && !*req.EnforcePolicyGate,
		Properties:     inputProperties(req.Properties), Comment: req.Comment,
	})
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	out := api.PromoteBuildResponse{Status: got.Status, PromotedPaths: got.PromotedPaths, SkippedPaths: got.SkippedPaths,
		BlockedItems: make([]api.BlockedPromotionItem, 0, len(got.BlockedItems))}
	for _, item := range got.BlockedItems {
		out.BlockedItems = append(out.BlockedItems, api.BlockedPromotionItem{Path: item.Path, Code: string(item.Code), Message: item.Message})
	}
	if got.Promotion != nil {
		p := mapBuildPromotion(*got.Promotion)
		out.Promotion = &p
	}
	return &promoteBuildOutput{Body: out}, nil
}

func inputBuild(req api.CreateBuildRequest) (domain.Build, error) {
	b := domain.Build{Name: req.Name, Number: req.Number, Status: req.Status, VCSURL: req.VCSURL, VCSRevision: req.VCSRevision,
		VCSBranch: req.VCSBranch, CIURL: req.CIURL, StartedAt: req.StartedAt, Properties: inputProperties(req.Properties)}
	for _, ref := range req.Artifacts {
		repo, err := parseBuildRepoID(ref.RepositoryID)
		if err != nil {
			return b, err
		}
		a := domain.BuildArtifact{RepositoryID: repo, Path: ref.Path, SHA256: ref.SHA256, ModuleName: ref.ModuleName}
		if ref.AssetID != "" {
			id, err := domain.ParseAssetID(ref.AssetID)
			if err != nil || id.IsZero() {
				return b, domain.InvalidInput("invalid build asset ID")
			}
			a.AssetID = &id
		}
		b.Artifacts = append(b.Artifacts, a)
	}
	for _, ref := range req.Dependencies {
		d := domain.BuildDependency{Path: ref.Path, SHA256: ref.SHA256, Scope: ref.Scope, ModuleName: ref.ModuleName}
		if ref.RepositoryID != nil && *ref.RepositoryID != "" {
			id, err := parseBuildRepoID(*ref.RepositoryID)
			if err != nil {
				return b, err
			}
			d.RepositoryID = &id
		}
		b.Dependencies = append(b.Dependencies, d)
	}
	return b, nil
}

func optionalID[T interface{ String() string }](id *T) *string {
	if id == nil {
		return nil
	}
	s := (*id).String()
	return &s
}

func mapBuildSummary(b domain.Build) api.BuildSummary {
	return api.BuildSummary{ID: b.ID.String(), Name: b.Name, Number: b.Number, Status: b.Status, VCSURL: b.VCSURL,
		VCSRevision: b.VCSRevision, VCSBranch: b.VCSBranch, CIURL: b.CIURL, StartedAt: b.StartedAt,
		CreatedBy: optionalID(b.CreatedBy), CreatedAt: b.CreatedAt, ArtifactCount: b.ArtifactCount}
}

func mapBuild(b domain.Build) api.BuildDetail {
	out := api.BuildDetail{BuildSummary: mapBuildSummary(b), Properties: mapProperties(b.Properties),
		Artifacts: make([]api.BuildArtifact, 0, len(b.Artifacts)), Dependencies: make([]api.BuildDependency, 0, len(b.Dependencies)),
		Promotions: make([]api.BuildPromotion, 0, len(b.Promotions))}
	for _, a := range b.Artifacts {
		out.Artifacts = append(out.Artifacts, api.BuildArtifact{RepositoryID: a.RepositoryID.String(), AssetID: optionalID(a.AssetID),
			Path: a.Path, SHA256: a.SHA256, SizeBytes: a.SizeBytes, ModuleName: a.ModuleName})
	}
	for _, d := range b.Dependencies {
		out.Dependencies = append(out.Dependencies, api.BuildDependency{RepositoryID: optionalID(d.RepositoryID), Path: d.Path,
			SHA256: d.SHA256, Scope: d.Scope, ModuleName: d.ModuleName})
	}
	for _, p := range b.Promotions {
		out.Promotions = append(out.Promotions, mapBuildPromotion(p))
	}
	return out
}

func mapBuildPromotion(p domain.BuildPromotion) api.BuildPromotion {
	return api.BuildPromotion{ID: p.ID.String(), BuildID: p.BuildID.String(), SourceRepositoryID: p.SourceRepositoryID.String(),
		TargetRepositoryID: p.TargetRepositoryID.String(), Status: p.Status, Comment: p.Comment, PromotedCount: p.PromotedCount,
		SkippedCount: p.SkippedCount, PromotedBy: optionalID(p.PromotedBy), CreatedAt: p.CreatedAt}
}
