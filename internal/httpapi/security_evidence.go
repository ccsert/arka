package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/security"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

func (s *Server) registerSecurityEvidenceRoutes() {
	path := repositorySecurityPath
	huma.Register(s.humaAPI, securityOp("listQuarantineAllowlists", http.MethodGet, path+"/allowlists", "List quarantine exceptions", 200),
		func(ctx context.Context, in *SecurityRepoPath) (*securityBody[api.QuarantineAllowlistList], error) {
			repo, err := s.securityCapabilityRepository(ctx, in.ID, domain.CapWaiverManage, domain.PermAdmin, "")
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			list, err := s.security.ListQuarantineAllowlists(ctx, repo.ID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &securityBody[api.QuarantineAllowlistList]{Body: api.QuarantineAllowlistList{Items: mapSecurityItems(list, mapQuarantineAllowlist), Total: int64(len(list))}}, nil
		})
	huma.Register(s.humaAPI, securityOp("createQuarantineAllowlist", http.MethodPost, path+"/allowlists", "Create a quarantine exception", 201),
		func(ctx context.Context, in *securityRepoBody[api.CreateQuarantineAllowlistRequest]) (*securityBody[api.QuarantineAllowlist], error) {
			repo, err := s.securityCapabilityRepository(ctx, in.ID, domain.CapWaiverManage, domain.PermAdmin, "")
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			b := in.Body
			prefix, err := auth.NormalizePathPrefix(b.AssetPath)
			if err != nil || strings.Contains(prefix, "*") {
				return nil, toAPIError(ctx, domain.InvalidInput("invalid asset path prefix"))
			}
			v := domain.QuarantineAllowlist{ID: domain.NewQuarantineAllowlistID(), RepoID: repo.ID, CVEID: strings.ToUpper(strings.TrimSpace(b.CVEID)),
				AssetPath: prefix, SHA256: strings.ToLower(b.SHA256), Reason: strings.TrimSpace(b.Reason), CreatedBy: auth.PrincipalFrom(ctx).Username, ExpiresAt: b.ExpiresAt}
			if v.Reason == "" || (v.CVEID == "" && v.AssetPath == "" && v.SHA256 == "") {
				return nil, toAPIError(ctx, domain.InvalidInput("an exception requires a reason and a CVE, path, or digest"))
			}
			out, err := s.security.CreateQuarantineAllowlist(ctx, v)
			return securityResponse(ctx, out, err, mapQuarantineAllowlist)
		})
	huma.Register(s.humaAPI, securityOp("deleteQuarantineAllowlist", http.MethodDelete, path+"/allowlists/{allowlistId}", "Delete a quarantine exception", 204),
		func(ctx context.Context, in *struct {
			SecurityRepoPath
			AllowlistID string `path:"allowlistId" format:"uuid"`
		}) (*struct{}, error) {
			repo, err := s.securityCapabilityRepository(ctx, in.ID, domain.CapWaiverManage, domain.PermAdmin, "")
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			id, err := parseSecurityID(in.AllowlistID, domain.ParseQuarantineAllowlistID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return nil, toAPIError(ctx, s.security.DeleteQuarantineAllowlist(ctx, repo.ID, id))
		})
	huma.Register(s.humaAPI, securityOp("listRepositorySBOMs", http.MethodGet, path+"/sboms", "List repository SBOMs", 200),
		func(ctx context.Context, in *SecurityEvidenceFilter) (*securityBody[api.AssetSBOMList], error) {
			repo, err := s.securityRepository(ctx, in.ID, domain.PermRead, in.Path, false)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			items, err := s.security.ListAssetSBOMs(ctx, repo.ID, in.Path)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &securityBody[api.AssetSBOMList]{Body: api.AssetSBOMList{Items: mapSecurityItems(items, mapAssetSBOM), Total: int64(len(items))}}, nil
		})
	huma.Register(s.humaAPI, securityOp("upsertAssetSBOM", http.MethodPut, path+"/sboms", "Attach an SPDX or CycloneDX SBOM", 200),
		func(ctx context.Context, in *securityRepoBody[api.UpsertSBOMRequest]) (*securityBody[api.AssetSBOM], error) {
			b := in.Body
			asset, err := s.securityAsset(ctx, in.ID, b.AssetPath, b.SHA256, domain.PermWrite)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			version, count, err := security.ValidateAndParseSBOM(b.Format, b.Document)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			value, err := s.security.UpsertAssetSBOM(ctx, domain.AssetSBOM{ID: domain.NewSBOMID(), RepoID: asset.RepoID, AssetID: &asset.ID,
				AssetPath: asset.Path, SHA256: asset.SHA256, Format: b.Format, SpecVersion: version, ComponentCount: count, Document: b.Document, UploadedBy: auth.PrincipalFrom(ctx).Username})
			return securityResponse(ctx, value, err, mapAssetSBOM)
		})
	huma.Register(s.humaAPI, securityOp("deleteAssetSBOM", http.MethodDelete, path+"/sboms/{sbomId}", "Delete an asset SBOM", 204),
		func(ctx context.Context, in *struct {
			SecurityRepoPath
			SBOMID string `path:"sbomId" format:"uuid"`
		}) (*struct{}, error) {
			return deleteSecurityEvidence(ctx, s, in.ID, in.SBOMID, domain.ParseSBOMID, spi.SecurityStore.DeleteAssetSBOM)
		})
	huma.Register(s.humaAPI, securityOp("listAssetSignatures", http.MethodGet, path+"/signatures", "List artifact signatures", 200),
		func(ctx context.Context, in *SecurityEvidenceFilter) (*securityBody[api.AssetSignatureList], error) {
			repo, err := s.securityRepository(ctx, in.ID, domain.PermRead, in.Path, false)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			items, err := s.security.ListAssetSignatures(ctx, repo.ID, in.Path)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &securityBody[api.AssetSignatureList]{Body: api.AssetSignatureList{Items: mapSecurityItems(items, mapAssetSignature), Total: int64(len(items))}}, nil
		})
	huma.Register(s.humaAPI, securityOp("attachAssetSignature", http.MethodPost, path+"/signatures", "Verify and attach an artifact signature", 201),
		func(ctx context.Context, in *securityRepoBody[api.AttachAssetSignatureRequest]) (*securityBody[api.AssetSignature], error) {
			b := in.Body
			asset, err := s.securityAsset(ctx, in.ID, b.AssetPath, b.SHA256, domain.PermWrite)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if s.securityService == nil {
				return nil, toAPIError(ctx, domain.StorageError("security service unavailable", nil))
			}
			if b.PayloadBase64 != "" {
				raw, err := base64.StdEncoding.Strict().DecodeString(b.PayloadBase64)
				if err != nil || !json.Valid(raw) {
					return nil, toAPIError(ctx, domain.InvalidInput("payloadBase64 must encode valid JSON"))
				}
				b.Payload = raw
			}
			if len(b.Payload) == 0 {
				b.Payload = json.RawMessage("{}")
			}
			principal := auth.PrincipalFrom(ctx)
			v := domain.AssetSignature{ID: domain.NewAssetSignatureID(), RepoID: asset.RepoID, AssetID: &asset.ID, AssetPath: asset.Path, SHA256: asset.SHA256,
				Scheme: b.Scheme, KeyID: b.KeyID, PublicKeyPEM: b.PublicKeyPEM, Signature: b.Signature, Payload: b.Payload, CreatedBy: principal.Username}
			value, err := s.securityService.AttachSignature(ctx, v)
			return securityResponse(ctx, value, err, mapAssetSignature)
		})
	huma.Register(s.humaAPI, securityOp("deleteAssetSignature", http.MethodDelete, path+"/signatures/{signatureId}", "Delete an artifact signature", 204),
		func(ctx context.Context, in *struct {
			SecurityRepoPath
			SignatureID string `path:"signatureId" format:"uuid"`
		}) (*struct{}, error) {
			return deleteSecurityEvidence(ctx, s, in.ID, in.SignatureID, domain.ParseAssetSignatureID, spi.SecurityStore.DeleteAssetSignature)
		})
}

// Page handlers call this only for authenticated users and assets already filtered by repository read scope.
func (s *Server) assetEvidenceForPage(ctx context.Context, repoID domain.RepoID, assets []api.Asset) (*api.AssetEvidenceStatusList, bool) {
	evidence, err := s.readAssetEvidence(ctx, repoID, assets)
	if err != nil {
		slog.WarnContext(ctx, "could not load evidence for asset page", "repoId", repoID, "error", err)
		return nil, true
	}
	return evidence, false
}

func (s *Server) readAssetEvidence(ctx context.Context, repoID domain.RepoID, assets []api.Asset) (*api.AssetEvidenceStatusList, error) {
	if err := s.securityAvailable(); err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return &api.AssetEvidenceStatusList{Items: []api.AssetEvidenceStatus{}}, nil
	}
	keys := make([]spi.AssetEvidenceKey, 0, len(assets))
	for _, asset := range assets {
		keys = append(keys, spi.AssetEvidenceKey{Path: asset.Path, SHA256: asset.SHA256})
	}
	rows, err := s.security.ListAssetEvidenceStatuses(ctx, repoID, keys)
	if err != nil {
		return nil, err
	}
	items := mapSecurityItems(rows, func(status spi.AssetEvidenceStatus) api.AssetEvidenceStatus {
		return api.AssetEvidenceStatus{
			Path: status.Path, SHA256: status.SHA256, ScanStatus: status.ScanStatus,
			CriticalCount: status.CriticalCount, HighCount: status.HighCount, VerifiedSignature: status.VerifiedSignature,
		}
	})
	return &api.AssetEvidenceStatusList{Items: items, Total: int64(len(items))}, nil
}
