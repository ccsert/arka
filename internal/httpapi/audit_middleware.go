package httpapi

import (
	"net/http"

	"github.com/ccsert/arka/internal/auth"
	"github.com/danielgtaylor/huma/v2"
)

type auditMapping struct {
	action       string
	resourceType string
}

type safetyNetAuditDetail struct {
	OperationID string `json:"operationId"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Status      int    `json:"status"`
	ClientIP    string `json:"clientIp,omitempty"`
	AuthMethod  string `json:"authMethod,omitempty"`
}

type auditExportDetail struct {
	Format     string `json:"format"`
	ClientIP   string `json:"clientIp,omitempty"`
	AuthMethod string `json:"authMethod,omitempty"`
}

var auditOperationCatalog = map[string]auditMapping{
	"login":                          {"auth.login", "auth"},
	"completeOIDCCallback":           {"auth.oidc.login", "auth"},
	"exchangeWorkloadOIDCToken":      {"workload_oidc.token.exchange", "workload_oidc_provider"},
	"changeMyPassword":               {"auth.password.change", "user"},
	"createUser":                     {"user.create", "user"},
	"updateUser":                     {"user.update", "user"},
	"createMyToken":                  {"token.create", "api_token"},
	"revokeToken":                    {"token.revoke", "api_token"},
	"createTeam":                     {"team.create", "team"},
	"updateTeam":                     {"team.update", "team"},
	"deleteTeam":                     {"team.delete", "team"},
	"addTeamMember":                  {"team.member.add", "team"},
	"removeTeamMember":               {"team.member.remove", "team"},
	"upsertOIDCProvider":             {"oidc_provider.upsert", "oidc_provider"},
	"deleteOIDCProvider":             {"oidc_provider.delete", "oidc_provider"},
	"upsertLDAPProvider":             {"ldap_provider.upsert", "ldap_provider"},
	"deleteLDAPProvider":             {"ldap_provider.delete", "ldap_provider"},
	"testLDAPProvider":               {"ldap_provider.test", "ldap_provider"},
	"createWorkloadOIDCProvider":     {"workload_oidc.provider.create", "workload_oidc_provider"},
	"updateWorkloadOIDCProvider":     {"workload_oidc.provider.update", "workload_oidc_provider"},
	"deleteWorkloadOIDCProvider":     {"workload_oidc.provider.delete", "workload_oidc_provider"},
	"createRepository":               {"repository.create.attempt", "repository"},
	"updateRepository":               {"repository.update.attempt", "repository"},
	"deleteRepository":               {"repository.delete.attempt", "repository"},
	"promoteRepository":              {"repository.promote.attempt", "repository"},
	"upsertRepositoryGrant":          {"repository.grant.upsert", "repository_grant"},
	"deleteRepositoryGrant":          {"repository.grant.delete", "repository_grant"},
	"upsertRepositoryRetention":      {"retention.policy.upsert", "repository"},
	"runRepositoryRetention":         {"retention.run", "repository"},
	"deleteRepositoryAsset":          {"asset.delete.attempt", "asset"},
	"deleteRepositoryDirectory":      {"directory.delete.attempt", "directory"},
	"setAssetProperties":             {"asset.properties.update.attempt", "asset"},
	"deleteAssetProperty":            {"asset.properties.update.attempt", "asset"},
	"createBuild":                    {"build.publish.attempt", "build"},
	"deleteBuild":                    {"build.delete", "build"},
	"promoteBuild":                   {"build.promote.attempt", "build"},
	"generateSigningKey":             {"signing_key.generate", "signing_key"},
	"activateSigningKey":             {"signing_key.activate", "signing_key"},
	"deleteSigningKey":               {"signing_key.delete", "signing_key"},
	"upsertRepositorySecurityPolicy": {"security.policy.upsert", "repository"},
	"updateRepositoryLicensePolicy":  {"license.policy.update", "repository"},
	"createQuarantineAllowlist":      {"security.allowlist.create", "quarantine_allowlist"},
	"deleteQuarantineAllowlist":      {"security.allowlist.delete", "quarantine_allowlist"},
	"upsertAssetSBOM":                {"security.sbom.upsert", "asset_sbom"},
	"deleteAssetSBOM":                {"security.sbom.delete", "asset_sbom"},
	"attachAssetSignature":           {"security.signature.attach", "asset_signature"},
	"deleteAssetSignature":           {"security.signature.delete", "asset_signature"},
	"triggerRepositoryScan":          {"security.scan.trigger", "repository"},
	"createStoragePool":              {"storage_pool.create", "storage_pool"},
	"updateStoragePool":              {"storage_pool.update", "storage_pool"},
	"deleteStoragePool":              {"storage_pool.delete", "storage_pool"},
	"testStoragePool":                {"storage_pool.test", "storage_pool"},
	"runBlobGC":                      {"blob_gc.run", "blob_gc"},
	"updateOutboundProxy":            {"outbound_proxy.update", "outbound_proxy"},
	"createRoutingRule":              {"routing_rule.create", "routing_rule"},
	"updateRoutingRule":              {"routing_rule.update", "routing_rule"},
	"deleteRoutingRule":              {"routing_rule.delete", "routing_rule"},
	"createContentSelector":          {"content_selector.create", "content_selector"},
	"updateContentSelector":          {"content_selector.update", "content_selector"},
	"deleteContentSelector":          {"content_selector.delete", "content_selector"},
	"createWebhook":                  {"webhook.create", "webhook"},
	"updateWebhook":                  {"webhook.update", "webhook"},
	"deleteWebhook":                  {"webhook.delete", "webhook"},
	"testWebhook":                    {"webhook.test", "webhook"},
	"replayWebhookDelivery":          {"webhook.delivery.replay", "webhook_delivery"},
	"enqueueJob":                     {"job.enqueue", "job"},
	"cancelJob":                      {"job.cancel", "job"},
	"setJobAcknowledgement":          {"job.acknowledgement.update", "job"},
	"retryJob":                       {"job.retry", "job"},
	"createMigrationSource":          {"migration_source.create", "migration_source"},
	"deleteMigrationSource":          {"migration_source.delete", "migration_source"},
	"testMigrationSource":            {"migration_source.test", "migration_source"},
	"preflightMigrationSource":       {"migration_source.preflight", "migration_source"},
	"provisionFromMigrationSource":   {"migration_source.provision", "migration_source"},
	"verifyMigrationParity":          {"migration.verify", "migration_source"},
	"startMigrationJob":              {"migration_job.start", "migration_job"},
	"resumeMigrationJob":             {"migration_job.resume", "migration_job"},
	"retryFailedMigrationItems":      {"migration_job.retry_failed", "migration_job"},
	"syncMigrationCutover":           {"migration_cutover.sync", "migration_job"},
	"updateSystemBranding":           {"system.branding.update", "system_branding"},
	"resetSystemBranding":            {"system.branding.reset", "system_branding"},
}

func isPreviewOnlyOperation(opID string) bool {
	switch opID {
	case "previewContentSelector", "testRoutingRule", "previewDirectoryDelete":
		return true
	}
	return false
}

// auditSafetyNetMiddleware runs around every Huma /api/v1 operation so no mutating call,
// export, or authorization denial (401/403) can silently bypass the audit log.
func (s *Server) auditSafetyNetMiddleware(ctx huma.Context, next func(huma.Context)) {
	next(ctx)

	if s.kernel == nil || s.kernel.Store() == nil {
		return
	}
	reqCtx := ctx.Context()
	if auth.IsRequestAudited(reqCtx) {
		return
	}

	op := ctx.Operation()
	if op == nil {
		return
	}
	opID := op.OperationID
	method := ctx.Method()
	status := ctx.Status()
	if status == 0 {
		status = http.StatusOK
	}
	urlPath := ctx.URL().Path
	p := auth.PrincipalFrom(reqCtx)
	clientIP := auth.ClientIPFrom(reqCtx)

	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		if !s.allowDeniedAudit(clientIP, urlPath) {
			return
		}
		actor := p.Username
		if actor == "" {
			actor = "anonymous"
		}
		resourceType := "api"
		if mapped, ok := auditOperationCatalog[opID]; ok {
			resourceType = mapped.resourceType
		}
		s.recordAudit(reqCtx, actor, "auth.access.denied", resourceType, extractAuditResourceID(ctx), "denied", safetyNetAuditDetail{
			OperationID: opID,
			Method:      method,
			Path:        urlPath,
			Status:      status,
			ClientIP:    clientIP,
			AuthMethod:  p.AuthMethod,
		})
		return
	}

	if opID == "exportAuditEvents" && status < 400 {
		format := ctx.Query("format")
		if format == "" {
			format = "csv"
		}
		s.recordPrincipalAudit(reqCtx, "audit.export", "audit", "global", "success", auditExportDetail{
			Format:     format,
			ClientIP:   clientIP,
			AuthMethod: p.AuthMethod,
		})
		return
	}

	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return
	}

	if isPreviewOnlyOperation(opID) && status < 400 {
		return
	}

	mapping, ok := auditOperationCatalog[opID]
	if !ok {
		mapping = auditMapping{action: "api." + opID, resourceType: "api"}
	}
	outcome := "success"
	if status >= 400 {
		outcome = "failure"
	}
	s.recordPrincipalAudit(reqCtx, mapping.action, mapping.resourceType, extractAuditResourceID(ctx), outcome, safetyNetAuditDetail{
		OperationID: opID,
		Method:      method,
		Path:        urlPath,
		Status:      status,
		ClientIP:    clientIP,
		AuthMethod:  p.AuthMethod,
	})
}

func extractAuditResourceID(ctx huma.Context) string {
	for _, key := range []string{"id", "provider", "allowlistId", "sbomId", "signatureId", "grantId", "assetId", "userId"} {
		if val := ctx.Param(key); val != "" {
			return val
		}
	}
	return "global"
}
