package auth

import (
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

// ParseAPITokenScopes returns the highest permission in the list. Empty
// scopes retain the owner's existing permissions without a token ceiling.
func ParseAPITokenScopes(scopes []string) (domain.Permission, error) {
	var ceiling domain.Permission
	for _, scope := range scopes {
		permission := domain.Permission(scope)
		if !permission.Valid() {
			return "", domain.InvalidInput("API token scopes must be read, write, or admin")
		}
		if !permissionSatisfies(ceiling, permission) {
			ceiling = permission
		}
	}
	return ceiling, nil
}

// APITokenAllows applies the credential ceiling only. Callers still check the
// principal's user role, platform capabilities or repository grants.
func APITokenAllows(p domain.Principal, required domain.Permission) bool {
	return p.APITokenPermission == "" || permissionSatisfies(p.APITokenPermission, required)
}

// These exchanges mint a user session without a credential permission ceiling.
func unscopedProtocolSessionRequest(r *http.Request) bool {
	if r.URL.Path == "/v2/token" {
		return true
	}
	repositoryPath, inRepository := strings.CutPrefix(r.URL.Path, "/repository/")
	_, relativePath, hasPath := strings.Cut(repositoryPath, "/")
	_, _, basic := r.BasicAuth()
	return inRepository && hasPath && basic &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		strings.Trim(strings.TrimSpace(relativePath), "/") == "v2/users/authenticate"
}
