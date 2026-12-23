package httpapi

import (
	"encoding/json"
	"slices"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

// Management operations default to admin scope. Explicit exceptions preserve
// artifact access and delegated reads while leaving each route's RBAC in place.
func enforceAPITokenScope(ctx huma.Context, next func(huma.Context)) {
	p := auth.PrincipalFrom(ctx.Context())
	if p.APITokenPermission == "" {
		next(ctx)
		return
	}

	required := domain.PermAdmin
	switch ctx.Operation().OperationID {
	case "createMyToken", "revokeToken", "changeMyPassword":
		writeAPITokenScopeError(ctx, "scoped API tokens cannot manage credentials")
		return
	case "getCurrentPrincipal", "listMyTokens", "getHealth", "getReadiness", "getOverview", "getSystemBranding",
		"listFormats", "listRepositories", "getRepository", "getRepositorySnippets", "searchAssets",
		"getAssetProperties", "listBuilds", "getBuild",
		"listRepositoryArtifacts", "listRepositoryAssets", "browseRepositoryTree", "getRepositoryAssetDetail", "getRepositoryHTMLReport", "listRepositoryReports",
		"getRepositoryLicenseCompliance", "getRepositorySecurityPolicy", "listRepositoryScans", "getVulnerabilityScan",
		"listRepositorySBOMs", "getAssetSBOM", "listAssetSignatures", "listAuditEvents", "exportAuditEvents":
		required = domain.PermRead
	case "setAssetProperties", "deleteAssetProperty", "createBuild", "deleteBuild", "promoteBuild",
		"deleteRepositoryAsset", "getAssetDeleteImpact", "previewDirectoryDelete", "deleteRepositoryDirectory", "upsertAssetSBOM", "attachAssetSignature":
		required = domain.PermWrite
	}
	if !auth.APITokenAllows(p, required) {
		writeAPITokenScopeError(ctx, "API token scope does not permit this operation")
		return
	}
	next(ctx)
}

func writeAPITokenScopeError(ctx huma.Context, detail string) {
	problem := toAPIError(ctx.Context(), domain.Forbidden(detail)).(*problemDetail)
	ctx.SetHeader("Content-Type", "application/problem+json")
	ctx.SetStatus(problem.Status)
	_ = json.NewEncoder(ctx.BodyWriter()).Encode(problem)
}

// The directory also admits repositories through platform capabilities.
// Keep entries that retain read or admin access after the token ceiling.
func filterAPITokenRepositoryActions(ctx huma.Context, _ string, body any) (any, error) {
	p := auth.PrincipalFrom(ctx.Context())
	if auth.APITokenAllows(p, domain.PermAdmin) {
		return body, nil
	}
	if value, ok := body.(api.RepositoryList); ok {
		for i := range value.Items {
			value.Items[i].AllowedActions = scopedRepositoryActions(p, value.Items[i].AllowedActions)
		}
		value.Items = slices.DeleteFunc(value.Items, func(repo api.Repository) bool {
			return !repositoryActionsPermitDetails(repo.AllowedActions)
		})
		value.Total = len(value.Items)
		return value, nil
	}
	return body, nil
}

func repositoryActionsPermitDetails(actions []string) bool {
	return slices.Contains(actions, string(domain.PermRead)) || slices.Contains(actions, string(domain.PermAdmin))
}

func scopedRepositoryActions(p domain.Principal, actions []string) []string {
	if auth.APITokenAllows(p, domain.PermAdmin) {
		return actions
	}
	return slices.DeleteFunc(slices.Clone(actions), func(action string) bool {
		return !auth.APITokenAllows(p, domain.Permission(action))
	})
}
