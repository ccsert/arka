package client

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"

	"github.com/ccsert/arka/pkg/api"
)

type SecurityScanFilter struct {
	Path          string
	Limit, Offset int
}

func repositorySecurityPath(repo, resource string) string {
	return "/api/v1/repositories/" + url.PathEscape(repo) + "/security/" + resource
}
func securityEvidencePath(repo, resource, path string) string {
	result := repositorySecurityPath(repo, resource)
	if path != "" {
		result += "?" + url.Values{"path": {path}}.Encode()
	}
	return result
}
func securityJSON[T any](c *Client, ctx context.Context, method, path string, in any) (T, error) {
	var out T
	err := c.doJSON(ctx, method, path, in, &out)
	return out, err
}

func (c *Client) GetRepositorySecurityPolicy(ctx context.Context, repo string) (api.SecurityPolicy, error) {
	return securityJSON[api.SecurityPolicy](c, ctx, http.MethodGet, repositorySecurityPath(repo, "policy"), nil)
}

func (c *Client) UpsertRepositorySecurityPolicy(ctx context.Context, repo string, in api.UpsertSecurityPolicyRequest) (api.SecurityPolicy, error) {
	return securityJSON[api.SecurityPolicy](c, ctx, http.MethodPut, repositorySecurityPath(repo, "policy"), in)
}

func (c *Client) ListRepositoryScans(ctx context.Context, repo string, filter SecurityScanFilter) (api.VulnerabilityScanList, error) {
	q := url.Values{}
	if filter.Path != "" {
		q.Set("path", filter.Path)
	}
	if filter.Limit != 0 {
		q.Set("limit", strconv.Itoa(filter.Limit))
	}
	if filter.Offset != 0 {
		q.Set("offset", strconv.Itoa(filter.Offset))
	}
	path := repositorySecurityPath(repo, "scans")
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return securityJSON[api.VulnerabilityScanList](c, ctx, http.MethodGet, path, nil)
}

func (c *Client) TriggerRepositoryScan(ctx context.Context, repo string, in api.TriggerScanRequest) (api.VulnerabilityScan, error) {
	return securityJSON[api.VulnerabilityScan](c, ctx, http.MethodPost, repositorySecurityPath(repo, "scans"), in)
}

func (c *Client) GetVulnerabilityScan(ctx context.Context, id string) (api.VulnerabilityScan, error) {
	return securityJSON[api.VulnerabilityScan](c, ctx, http.MethodGet, "/api/v1/security/scans/"+url.PathEscape(id), nil)
}

func (c *Client) ListQuarantineAllowlists(ctx context.Context, repo string) (api.QuarantineAllowlistList, error) {
	return securityJSON[api.QuarantineAllowlistList](c, ctx, http.MethodGet, repositorySecurityPath(repo, "allowlists"), nil)
}

func (c *Client) CreateQuarantineAllowlist(ctx context.Context, repo string, in api.CreateQuarantineAllowlistRequest) (api.QuarantineAllowlist, error) {
	return securityJSON[api.QuarantineAllowlist](c, ctx, http.MethodPost, repositorySecurityPath(repo, "allowlists"), in)
}

func (c *Client) DeleteQuarantineAllowlist(ctx context.Context, repo, id string) error {
	return c.doJSON(ctx, http.MethodDelete, repositorySecurityPath(repo, "allowlists")+"/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListRepositorySBOMs(ctx context.Context, repo, path string) (api.AssetSBOMList, error) {
	return securityJSON[api.AssetSBOMList](c, ctx, http.MethodGet, securityEvidencePath(repo, "sboms", path), nil)
}

func (c *Client) UpsertAssetSBOM(ctx context.Context, repo string, in api.UpsertSBOMRequest) (api.AssetSBOM, error) {
	return securityJSON[api.AssetSBOM](c, ctx, http.MethodPut, repositorySecurityPath(repo, "sboms"), in)
}

func (c *Client) DeleteAssetSBOM(ctx context.Context, repo, id string) error {
	return c.doJSON(ctx, http.MethodDelete, repositorySecurityPath(repo, "sboms")+"/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListAssetSignatures(ctx context.Context, repo, path string) (api.AssetSignatureList, error) {
	return securityJSON[api.AssetSignatureList](c, ctx, http.MethodGet, securityEvidencePath(repo, "signatures", path), nil)
}

func (c *Client) AttachAssetSignature(ctx context.Context, repo string, in api.AttachAssetSignatureRequest) (api.AssetSignature, error) {
	if len(in.Payload) > 0 && in.PayloadBase64 == "" {
		in.PayloadBase64 = base64.StdEncoding.EncodeToString(in.Payload)
		in.Payload = nil
	}
	return securityJSON[api.AssetSignature](c, ctx, http.MethodPost, repositorySecurityPath(repo, "signatures"), in)
}

func (c *Client) DeleteAssetSignature(ctx context.Context, repo, id string) error {
	return c.doJSON(ctx, http.MethodDelete, repositorySecurityPath(repo, "signatures")+"/"+url.PathEscape(id), nil, nil)
}

func (c *Client) ListSigningKeys(ctx context.Context) (api.SigningKeyList, error) {
	return securityJSON[api.SigningKeyList](c, ctx, http.MethodGet, "/api/v1/security/signing-keys", nil)
}

func (c *Client) GenerateSigningKey(ctx context.Context, in api.GenerateSigningKeyRequest) (api.SigningKey, error) {
	return securityJSON[api.SigningKey](c, ctx, http.MethodPost, "/api/v1/security/signing-keys/generate", in)
}

func (c *Client) GetSigningPublicKey(ctx context.Context, id string) (api.SigningPublicKey, error) {
	return securityJSON[api.SigningPublicKey](c, ctx, http.MethodGet, "/api/v1/security/signing-keys/"+url.PathEscape(id)+"/public-key", nil)
}

func (c *Client) DeleteSigningKey(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/v1/security/signing-keys/"+url.PathEscape(id), nil, nil)
}
