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
	case "getCurrentPrincipal", "listMyTokens", "getHealth", "getReadiness", "getOverview",
		"listFormats", "listRepositories", "getRepository", "getRepositorySnippets", "searchAssets",
		"listRepositoryArtifacts", "listRepositoryAssets", "browseRepositoryTree", "getRepositoryAssetDetail",
		"getRepositoryLicenseCompliance", "getRepositorySecurityPolicy", "listRepositoryScans", "getVulnerabilityScan",
		"listRepositorySBOMs", "getAssetSBOM", "listAssetSignatures", "listAuditEvents", "exportAuditEvents":
		required = domain.PermRead
	case "deleteRepositoryAsset", "previewDirectoryDelete", "deleteRepositoryDirectory", "upsertAssetSBOM", "attachAssetSignature":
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

// The repository directory can also advertise actions from platform
// capabilities. Apply the same token ceiling to those response hints.
func filterAPITokenRepositoryActions(ctx huma.Context, _ string, body any) (any, error) {
	p := auth.PrincipalFrom(ctx.Context())
	if auth.APITokenAllows(p, domain.PermAdmin) {
		return body, nil
	}
	filter := func(actions []string) []string {
		return slices.DeleteFunc(slices.Clone(actions), func(action string) bool {
			return !auth.APITokenAllows(p, domain.Permission(action))
		})
	}
	switch value := body.(type) {
	case api.Repository:
		value.AllowedActions = filter(value.AllowedActions)
		return value, nil
	case api.RepositoryList:
		for i := range value.Items {
			value.Items[i].AllowedActions = filter(value.Items[i].AllowedActions)
		}
		return value, nil
	default:
		return body, nil
	}
}
