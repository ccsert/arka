package auth

import "github.com/ccsert/arka/internal/domain"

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

// APITokenAllowsCapability applies the token ceiling to a platform capability
// already held by the account. Audit and scan reads are the read-only capabilities.
func APITokenAllowsCapability(p domain.Principal, capability string) bool {
	switch capability {
	case domain.CapAuditRead, domain.CapScanRead:
		return APITokenAllows(p, domain.PermRead)
	default:
		return APITokenAllows(p, domain.PermAdmin)
	}
}
