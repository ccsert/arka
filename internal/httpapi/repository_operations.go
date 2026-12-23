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

func (s *Server) registerRepositoryOperations() {
	const base = "/api/v1/repositories/{id}"
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getAssetDependencies", Method: http.MethodGet, Path: base + "/assets/dependencies", Summary: "Inspect the local dependencies of a hosted named reference (admin only)", Tags: []string{"Artifacts"}}, func(ctx context.Context, in *api.AssetDependenciesInput) (*struct{ Body api.ReferenceGraph }, error) {
		id, err := domain.ParseRepoID(in.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		graph, err := s.kernel.AssetDependencies(ctx, auth.PrincipalFrom(ctx), id, in.Subject, in.Name)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		return &struct{ Body api.ReferenceGraph }{*referenceGraphDTO(graph)}, nil
	})
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getProxyDiagnostics", Method: http.MethodGet, Path: base + "/proxy-diagnostics", Summary: "Inspect local proxy cache and upstream observations (admin only)", Tags: []string{"Repositories"}}, s.proxyDiagnostics(false))
	huma.Register(s.humaAPI, huma.Operation{OperationID: "checkProxyUpstream", Method: http.MethodPost, Path: base + "/proxy-diagnostics/check", Summary: "Send HEAD to the saved upstream base URL with repository egress controls (admin only)", Tags: []string{"Repositories"}}, s.proxyDiagnostics(true))
	huma.Register(s.humaAPI, huma.Operation{OperationID: "getAssetDeleteImpact", Method: http.MethodGet, Path: base + "/assets/delete-impact", Summary: "Check the current digest and recorded relationships before deleting a file", Tags: []string{"Artifacts"}}, func(ctx context.Context, in *api.AssetDeleteImpactInput) (*struct{ Body api.AssetDeleteImpact }, error) {
		id, err := domain.ParseRepoID(in.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		v, err := s.kernel.AssetDeleteImpact(ctx, auth.PrincipalFrom(ctx), id, in.Path, in.Subject, in.Name)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.AssetDeleteImpact{
			SharedRepositories: v.SharedRepositories, SharedPaths: v.SharedPaths, SharedRepositoryNames: v.SharedRepositoryNames,
			RecoveryDays: v.RecoveryDays, Path: v.Path, SHA256: v.SHA256, SizeBytes: v.SizeBytes, Detailed: v.Detailed, Held: v.Held, OtherPaths: v.OtherPaths, Siblings: v.Siblings, NamedReferences: v.NamedReferences, RelatedPaths: append([]string{}, v.RelatedPaths...), Items: []api.AssetBuildUse{}, Total: v.Total}
		out.Dependencies = referenceGraphDTO(v.Dependencies)
		if direct := v.Direct; direct != nil {
			out.Direct = &api.DirectReferences{Complete: direct.Complete, Manifests: direct.Manifests, Layers: direct.Layers, Blobs: direct.Blobs, Subject: direct.Subject, Digests: direct.Digests}
		}
		for _, b := range v.Builds {
			out.Items = append(out.Items, api.AssetBuildUse{BuildID: b.BuildID.String(), Name: b.Name, Number: b.Number, Kind: b.Kind})
		}
		return &struct{ Body api.AssetDeleteImpact }{out}, nil
	})
}
func (s *Server) proxyDiagnostics(probe bool) func(context.Context, *api.ProxyDiagnosticsInput) (*struct{ Body api.ProxyDiagnostics }, error) {
	return func(ctx context.Context, in *api.ProxyDiagnosticsInput) (*struct{ Body api.ProxyDiagnostics }, error) {
		id, err := domain.ParseRepoID(in.ID)
		if err != nil || id.IsZero() {
			return nil, toAPIError(ctx, domain.InvalidInput("invalid repository id"))
		}
		v, check, err := s.kernel.ProxyDiagnostics(ctx, auth.PrincipalFrom(ctx), id, probe)
		if err != nil {
			return nil, toAPIError(ctx, err)
		}
		out := api.ProxyDiagnostics{Hits: v.Hits, Misses: v.Misses, Missing: v.Missing, NegativeHits: v.Negative, Revalidated: v.Revalidated, Stale: v.Stale, Errors: v.Errors, Blocked: v.Blocked, Last: observation(v.Last), Failure: observation(v.Failure), Probe: observation(check)}
		if !v.Since.IsZero() {
			out.Since = &v.Since
		}
		return &struct{ Body api.ProxyDiagnostics }{out}, nil
	}
}
func observation(v *core.ProxyObservation) *api.ProxyObservation {
	if v == nil {
		return nil
	}
	return &api.ProxyObservation{At: v.At, DurationMS: v.DurationMS, Status: v.Status, Reason: v.Reason}
}

func referenceGraphDTO(v *domain.ReferenceGraph) *api.ReferenceGraph {
	if v == nil {
		return nil
	}
	out := api.ReferenceGraph{Complete: v.Complete, Manifests: v.Manifests, Layers: v.Layers, Blobs: v.Blobs,
		Referrers: v.Referrers, Missing: v.Missing, FirstMissing: v.FirstMissing, SharedBlobs: v.SharedBlobs, SharedRepositories: v.SharedRepositories}
	if top := v.Topology; top != nil {
		dto := &api.ReferenceTopology{Total: len(top.Nodes), Truncated: top.Truncated, Items: make([]api.ReferenceNode, len(top.Nodes)), Links: make([]api.ReferenceLink, len(top.Links))}
		for i, n := range top.Nodes {
			dto.Items[i] = api.ReferenceNode{Kind: n.Kind, Label: n.Label, Digest: n.Digest, MediaType: n.MediaType, SizeBytes: n.SizeBytes, Missing: n.Missing, SharedRepositories: n.SharedRepositories}
		}
		for i, l := range top.Links {
			dto.Links[i] = api.ReferenceLink(l)
		}
		out.Topology = dto
	}
	return &out
}
