package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/ccsert/arka/internal/auth"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/danielgtaylor/huma/v2"
)

type SecurityRepoPath struct {
	ID string `path:"id" format:"uuid"`
}
type SecurityEvidenceFilter struct {
	SecurityRepoPath
	Path string `query:"path" maxLength:"4096"`
}
type securityBody[T any] struct{ Body T }
type securityRepoBody[T any] struct {
	SecurityRepoPath
	Body T
}

func securityOp(id, method, path, summary string, status int) huma.Operation {
	return huma.Operation{OperationID: id, Method: method, Path: "/api/v1" + path, Summary: summary, Tags: []string{"Security"}, DefaultStatus: status}
}

const repositorySecurityPath = "/repositories/{id}/security"

func (s *Server) registerSecurityRoutes() {
	s.registerSecurityScanRoutes()
	s.registerSecurityEvidenceRoutes()
	s.registerSigningKeyRoutes()
}

func securityResponse[T, U any](ctx context.Context, value T, err error, convert func(T) U) (*securityBody[U], error) {
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return &securityBody[U]{Body: convert(value)}, nil
}

func parseSecurityID[T interface{ IsZero() bool }](raw string, parse func(string) (T, error)) (T, error) {
	id, err := parse(raw)
	if err != nil || id.IsZero() {
		return id, domain.InvalidInput("invalid security resource ID")
	}
	return id, nil
}

func (s *Server) securityAvailable() error {
	if s.kernel == nil || s.security == nil {
		return domain.StorageError("security storage unavailable", nil)
	}
	return nil
}

func (s *Server) requireSecurityAdmin(ctx context.Context) error {
	if err := auth.RequireAdmin(auth.PrincipalFrom(ctx)); err != nil {
		return err
	}
	return s.securityAvailable()
}

func (s *Server) securityRepository(ctx context.Context, raw string, perm domain.Permission, path string, discover bool) (domain.Repository, error) {
	principal := auth.PrincipalFrom(ctx)
	if perm == domain.PermAdmin {
		if err := s.requireSecurityAdmin(ctx); err != nil {
			return domain.Repository{}, err
		}
	} else if err := s.securityAvailable(); err != nil {
		return domain.Repository{}, err
	}
	id, err := parseSecurityID(raw, domain.ParseRepoID)
	if err != nil {
		return domain.Repository{}, err
	}
	repo, err := s.kernel.Store().GetRepository(ctx, id)
	if err != nil {
		return repo, err
	}
	if principal.Authenticated && principal.Role == domain.RoleAdmin {
		return repo, nil
	}
	scope := s.kernel.AssetScope(repo, path, nil)
	scope.RepoDiscoveryOnly = discover
	return repo, s.kernel.Auth().AuthorizeRepositoryScope(ctx, principal, repo, perm, scope)
}

// A platform capability is global. Without it, retain the route's existing
// repository and resource checks.
func (s *Server) securityCapabilityRepository(ctx context.Context, raw, capability string, perm domain.Permission, path string) (domain.Repository, error) {
	err := s.governancePermission(ctx, capability)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeUnauthorized) {
			return s.securityRepository(ctx, raw, perm, path, false)
		}
		return domain.Repository{}, err
	}
	if err := s.securityAvailable(); err != nil {
		return domain.Repository{}, err
	}
	id, err := parseSecurityID(raw, domain.ParseRepoID)
	if err != nil {
		return domain.Repository{}, err
	}
	return s.kernel.Store().GetRepository(ctx, id)
}

func (s *Server) securityAsset(ctx context.Context, repoID, path, sha string, perm domain.Permission) (domain.Asset, error) {
	repo, err := s.securityRepository(ctx, repoID, perm, path, false)
	if err != nil {
		return domain.Asset{}, err
	}
	asset, err := s.kernel.Store().GetAssetByPath(ctx, repo.ID, path)
	if err == nil && sha != "" && !strings.EqualFold(sha, asset.SHA256) {
		return domain.Asset{}, domain.Conflict("asset digest changed")
	}
	return asset, err
}

func (s *Server) registerSecurityScanRoutes() {
	path := repositorySecurityPath
	huma.Register(s.humaAPI, securityOp("getRepositorySecurityPolicy", http.MethodGet, path+"/policy", "Get repository security policy", 200),
		func(ctx context.Context, in *SecurityRepoPath) (*securityBody[api.SecurityPolicy], error) {
			repo, err := s.securityRepository(ctx, in.ID, domain.PermRead, "", true)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if s.securityService == nil {
				return nil, toAPIError(ctx, domain.StorageError("security service unavailable", nil))
			}
			value, err := s.securityService.Policy(ctx, repo.ID)
			return securityResponse(ctx, value, err, mapSecurityPolicy)
		})
	huma.Register(s.humaAPI, securityOp("upsertRepositorySecurityPolicy", http.MethodPut, path+"/policy", "Set repository security policy", 200),
		func(ctx context.Context, in *securityRepoBody[api.UpsertSecurityPolicyRequest]) (*securityBody[api.SecurityPolicy], error) {
			repo, err := s.securityRepository(ctx, in.ID, domain.PermAdmin, "", false)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if repo.Type == domain.RepoTypeGroup {
				return nil, toAPIError(ctx, domain.InvalidInput("security policies apply to hosted and proxy repositories; configure each member repository"))
			}
			b := in.Body
			v := domain.SecurityPolicy{ID: domain.NewSecurityPolicyID(), RepoID: repo.ID, ScanOnPublish: b.ScanOnPublish, QuarantineEnabled: b.QuarantineEnabled,
				BlockSeverity: domain.Severity(b.BlockSeverity), BlockUnscanned: b.BlockUnscanned, RequireSignature: b.RequireSignature, ScannerDriver: b.ScannerDriver}
			value, err := s.security.UpsertSecurityPolicy(ctx, v)
			return securityResponse(ctx, value, err, mapSecurityPolicy)
		})
	huma.Register(s.humaAPI, securityOp("listRepositoryScans", http.MethodGet, path+"/scans", "List vulnerability scans", 200),
		func(ctx context.Context, in *struct {
			SecurityEvidenceFilter
			Limit  int `query:"limit" default:"50" minimum:"1" maximum:"200"`
			Offset int `query:"offset" default:"0" minimum:"0"`
		}) (*securityBody[api.VulnerabilityScanList], error) {
			repo, err := s.securityCapabilityRepository(ctx, in.ID, domain.CapScanRead, domain.PermRead, in.Path)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			scans, total, err := s.security.ListVulnerabilityScans(ctx, repo.ID, in.Path, in.Limit, in.Offset)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &securityBody[api.VulnerabilityScanList]{Body: api.VulnerabilityScanList{Items: mapSecurityItems(scans, mapVulnerabilityScan), Total: total}}, nil
		})
	type triggerOutput struct {
		Status int
		Body   api.VulnerabilityScan
	}
	huma.Register(s.humaAPI, securityOp("triggerRepositoryScan", http.MethodPost, path+"/scans", "Queue a scan or ingest findings", 202),
		func(ctx context.Context, in *securityRepoBody[api.TriggerScanRequest]) (*triggerOutput, error) {
			b := in.Body
			asset, err := s.securityAsset(ctx, in.ID, b.AssetPath, b.SHA256, domain.PermAdmin)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if s.securityService == nil {
				return nil, toAPIError(ctx, domain.StorageError("security service unavailable", nil))
			}
			scanner := strings.TrimSpace(b.Scanner)
			var findings []domain.VulnerabilityFinding
			status := http.StatusAccepted
			if b.Findings != nil {
				status = http.StatusCreated
				findings = mapSecurityItems(*b.Findings, func(f api.VulnerabilityFinding) domain.VulnerabilityFinding {
					return domain.VulnerabilityFinding{ID: strings.TrimSpace(f.ID), Severity: domain.Severity(f.Severity), Package: f.Package,
						InstalledVersion: f.InstalledVersion, FixedVersion: f.FixedVersion, Title: f.Title, URL: f.URL}
				})
			} else if scanner == "" {
				policy, err := s.securityService.Policy(ctx, asset.RepoID)
				if err != nil {
					return nil, toAPIError(ctx, err)
				}
				scanner = policy.ScannerDriver
			}
			v, err := s.securityService.SubmitScan(ctx, asset, scanner, findings)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			return &triggerOutput{Status: status, Body: mapVulnerabilityScan(v)}, nil
		})
	huma.Register(s.humaAPI, securityOp("getVulnerabilityScan", http.MethodGet, "/security/scans/{scanId}", "Get vulnerability scan", 200),
		func(ctx context.Context, in *struct {
			ScanID string `path:"scanId" format:"uuid"`
		}) (*securityBody[api.VulnerabilityScan], error) {
			if err := s.securityAvailable(); err != nil {
				return nil, toAPIError(ctx, err)
			}
			id, err := parseSecurityID(in.ScanID, domain.ParseVulnerabilityScanID)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			scan, err := s.security.GetVulnerabilityScan(ctx, id)
			if err != nil {
				return nil, toAPIError(ctx, err)
			}
			if _, err = s.securityCapabilityRepository(ctx, scan.RepoID.String(), domain.CapScanRead, domain.PermRead, scan.AssetPath); err != nil {
				if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeNotFound) {
					return nil, toAPIError(ctx, domain.NotFound("vulnerability scan not found"))
				}
				return nil, toAPIError(ctx, err)
			}
			return securityResponse(ctx, scan, nil, mapVulnerabilityScan)
		})
}

func deleteSecurityEvidence[T interface{ IsZero() bool }](ctx context.Context, s *Server, repoID, raw string, parse func(string) (T, error),
	remove func(spi.SecurityStore, context.Context, domain.RepoID, T) error) (*struct{}, error) {
	repo, err := s.securityRepository(ctx, repoID, domain.PermAdmin, "", false)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	id, err := parseSecurityID(raw, parse)
	if err != nil {
		return nil, toAPIError(ctx, err)
	}
	return nil, toAPIError(ctx, remove(s.security, ctx, repo.ID, id))
}
