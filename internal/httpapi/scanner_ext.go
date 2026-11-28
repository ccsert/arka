package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/scanner/wire"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerScannerExtensionRoutes() {
	huma.Register(s.humaAPI, securityOp("getScannerStatus", http.MethodGet, "/security/scanner/status", "Get external scanner health and capacity", 200),
		func(ctx context.Context, _ *struct{}) (*securityBody[api.ScannerStatus], error) {
			if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
				return nil, toAPIError(ctx, err)
			}
			var out api.ScannerStatus
			if s.securityService != nil {
				configured, connected, st := s.securityService.ScannerStatus(ctx)
				out = api.ScannerStatus{
					Configured: configured, Connected: connected, Ready: st.Ready, Reason: st.Reason,
					SyftVersion: st.SyftVersion, GrypeVersion: st.GrypeVersion, DBVersion: st.DBVersion,
					DBSchema: st.DBSchema, DBBuiltAt: optionalSecurityTime(st.DBBuiltAt),
					DBReady: st.DBReady, DBAutoUpdate: st.DBAutoUpdate,
					Active: st.Active, MaxConcurrent: st.MaxConcurrent, QueueDepth: st.QueueDepth, MaxQueueDepth: st.MaxQueueDepth,
					DiskAvailableBytes: st.DiskAvailableBytes, DiskUsedBytes: st.DiskUsedBytes, DiskReservedBytes: st.DiskReservedBytes,
					DiskQuotaBytes: st.DiskQuotaBytes, DiskReady: st.DiskReady,
					QueueRejectedTotal: st.QueueRejectedTotal, DiskRejectedTotal: st.DiskRejectedTotal,
				}
			}
			return &securityBody[api.ScannerStatus]{Body: out}, nil
		})
	huma.Register(s.humaAPI, securityOp("getAssetSBOM", http.MethodGet, "/assets/{id}/sbom", "Get the asset SBOM documents", 200), s.getAssetSBOM)
}

func (s *Server) getAssetSBOM(ctx context.Context, in *api.AssetSBOMInput) (*securityBody[api.AssetSBOMResponse], error) {
	var out api.AssetSBOMResponse
	read := func(ctx context.Context) error {
		var err error
		out, err = s.assetSBOMResponse(ctx, in)
		return err
	}
	var err error
	if snapshots, ok := s.security.(interface {
		WithReadSnapshot(context.Context, func(context.Context) error) error
	}); ok {
		err = snapshots.WithReadSnapshot(ctx, read)
	} else {
		err = read(ctx)
	}
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &securityBody[api.AssetSBOMResponse]{Body: out}, nil
}

func (s *Server) assetSBOMResponse(ctx context.Context, in *api.AssetSBOMInput) (api.AssetSBOMResponse, error) {
	var out api.AssetSBOMResponse
	if err := s.securityAvailable(); err != nil {
		return out, err
	}
	assets, ok := s.kernel.Store().(interface {
		GetAssetByID(context.Context, domain.AssetID) (domain.Asset, error)
	})
	if !ok || s.securityService == nil {
		return out, domain.StorageError("asset SBOM storage unavailable", nil)
	}
	id, err := parseSecurityID(in.ID, domain.ParseAssetID)
	if err != nil {
		return out, err
	}
	asset, err := assets.GetAssetByID(ctx, id)
	if err != nil {
		return out, err
	}
	repo, err := s.assetSBOMRepository(ctx, in.RepositoryID, asset)
	if err != nil {
		return out, err
	}
	policy, err := s.securityService.Policy(ctx, repo.ID)
	if err != nil {
		return out, err
	}
	out = api.AssetSBOMResponse{Items: []api.AssetSBOMDocument{}, AssetID: asset.ID.String(),
		RepoID: repo.ID.String(), SHA256: asset.SHA256, PolicyRevision: policy.PolicyRevision}
	assessment, err := s.securityService.AssetLicense(ctx, repo, asset)
	if err != nil {
		return out, err
	}
	out.License = mapLicenseAssessment(assessment)
	evidence, err := s.securityService.ReadGeneratedSBOM(ctx, asset, repo.Type == domain.RepoTypeGroup && policy.GroupScanReuse)
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return out, err
	}
	added := make(map[string]bool, 2)
	for _, doc := range []struct {
		format, digest string
		raw            json.RawMessage
	}{{"cyclonedx", evidence.CycloneDXDigest, evidence.CycloneDX}, {"spdx", evidence.SPDXDigest, evidence.SPDX}} {
		if len(doc.raw) == 0 || (in.Format != "" && in.Format != doc.format) {
			continue
		}
		version, count, err := security.ValidateAndParseSBOM(doc.format, doc.raw)
		if err != nil {
			return out, domain.Internal("invalid stored scanner SBOM", err)
		}
		added[doc.format] = true
		out.Items = append(out.Items, api.AssetSBOMDocument{
			Format: doc.format, SpecVersion: version, ComponentCount: count, Document: doc.raw,
			DocumentSHA256: doc.digest, Source: "scanner", ScannerEngine: evidence.Engine,
			ScannerEngineVersion: evidence.EngineVersion, ScannerDBVersion: evidence.DBVersion, CreatedAt: evidence.CreatedAt,
		})
	}
	uploaded, err := s.security.ListAssetSBOMs(ctx, asset.RepoID, asset.Path)
	if err != nil {
		return out, err
	}
	for _, v := range uploaded {
		if v.SHA256 != asset.SHA256 || added[v.Format] || (in.Format != "" && in.Format != v.Format) {
			continue
		}
		digest := sha256.Sum256(v.Document)
		out.Items = append(out.Items, api.AssetSBOMDocument{Format: v.Format, SpecVersion: v.SpecVersion,
			ComponentCount: v.ComponentCount, Document: v.Document, DocumentSHA256: hex.EncodeToString(digest[:]),
			Source: "uploaded", CreatedAt: v.CreatedAt})
	}
	out.Total = len(out.Items)
	return out, nil
}

func (s *Server) assetSBOMRepository(ctx context.Context, requested string, asset domain.Asset) (domain.Repository, error) {
	if requested == "" {
		requested = asset.RepoID.String()
	}
	repo, err := s.securityRepository(ctx, requested, domain.PermRead, asset.Path, false)
	if domain.IsCode(err, domain.ErrCodeForbidden) {
		err = domain.NotFound("asset not found")
	}
	if err != nil || repo.ID == asset.RepoID {
		return repo, err
	}
	if repo.Type != domain.RepoTypeGroup {
		return repo, domain.NotFound("asset not found in repository")
	}
	members, err := s.kernel.ResolveGroupMembers(s.kernel.ProtocolAssetContext(ctx, repo, asset.Path), repo, auth.PrincipalFrom(ctx))
	if err != nil {
		return repo, err
	}
	for _, member := range members {
		if member.ID == asset.RepoID {
			return repo, nil
		}
	}
	return repo, domain.NotFound("asset not found in group")
}

func repositorySecurityPolicyUpdate(repo domain.Repository, current domain.SecurityPolicy, body api.UpsertSecurityPolicyRequest, actor string) (domain.SecurityPolicy, error) {
	if repo.Type == domain.RepoTypeGroup && body.ScanOnPublish {
		return current, domain.InvalidInput("enable publish scanning on the group member repositories")
	}
	groupReuse := current.GroupScanReuse
	if body.GroupScanReuse != nil {
		groupReuse = *body.GroupScanReuse
	}
	if repo.Type != domain.RepoTypeGroup && groupReuse {
		return current, domain.InvalidInput("group scan reuse requires a group repository")
	}
	ignored := current.IgnoredVulnerabilityIDs
	if body.IgnoredVulnerabilityIDs != nil {
		var err error
		ignored, err = normalizeIgnoredVulnerabilities(*body.IgnoredVulnerabilityIDs)
		if err != nil {
			return current, err
		}
	}
	driver := body.ScannerDriver
	switch {
	case driver == wire.SidecarDriver && body.ScannerExecution == "local":
		return current, domain.InvalidInput("sidecar driver requires sidecar execution")
	case body.ScannerExecution == "sidecar" && driver != "grype" && driver != wire.SidecarDriver:
		return current, domain.InvalidInput("sidecar execution requires Grype")
	case body.ScannerExecution == "sidecar" ||
		(driver == "grype" && body.ScannerExecution == "" && current.ScannerDriver == wire.SidecarDriver):
		driver = wire.SidecarDriver
	}
	next := domain.SecurityPolicy{
		ID: domain.NewSecurityPolicyID(), RepoID: repo.ID, ScanOnPublish: body.ScanOnPublish,
		QuarantineEnabled: body.QuarantineEnabled, BlockSeverity: domain.Severity(body.BlockSeverity),
		BlockUnscanned: body.BlockUnscanned, RequireSignature: body.RequireSignature, ScannerDriver: driver,
		GroupScanReuse: groupReuse, IgnoredVulnerabilityIDs: ignored, LicensePolicy: current.LicensePolicy,
	}
	return updateLicensePolicy(next, body.LicensePolicyInput, actor)
}

var ignoredVulnerabilityID = regexp.MustCompile(`^[A-Z0-9][A-Z0-9._:-]{0,127}$`)

func normalizeIgnoredVulnerabilities(ids []string) ([]string, error) {
	normalized := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.ToUpper(strings.TrimSpace(id))
		if !ignoredVulnerabilityID.MatchString(id) {
			return nil, domain.InvalidInput("invalid ignored vulnerability identifier")
		}
		normalized = append(normalized, id)
	}
	slices.Sort(normalized)
	return slices.Compact(normalized), nil
}
