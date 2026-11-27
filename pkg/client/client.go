package client

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/pkg/api"
)

// Client sends management and data-plane requests to Arka.
type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

func New(baseURL, token string) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		Token:      token,
		HTTPClient: &http.Client{Timeout: 60 * time.Second},
	}
}

// APIError retains the server's structured problem response.
type APIError struct{ api.ProblemError }

func (e *APIError) Error() string {
	return fmt.Sprintf("HTTP %d (%s): %s [requestId=%s]", e.Status, e.Code, e.Detail, e.RequestID)
}

func (c *Client) doJSON(ctx context.Context, id string, path map[string]string, query url.Values, in, out any) error {
	var body io.Reader
	if in != nil {
		// json.Marshal compacts RawMessage, which would change the signed bytes.
		if sig, ok := in.(api.AttachAssetSignatureRequest); ok && len(sig.Payload) > 0 && sig.PayloadBase64 == "" {
			sig.PayloadBase64 = base64.StdEncoding.EncodeToString(sig.Payload)
			sig.Payload = nil
			in = sig
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}

	raw, status, err := c.DoOperation(ctx, id, path, query, body)
	if err != nil {
		if ready, ok := out.(*api.ReadinessResponse); ok && status == http.StatusServiceUnavailable {
			var problem *APIError
			if errors.As(err, &problem) && problem.Readiness != nil {
				*ready = *problem.Readiness
			} else {
				var response api.ReadinessResponse
				if json.Unmarshal(raw, &response) == nil && response.Status != "" {
					*ready = response
				}
			}
		}
		return err
	}
	if out != nil && status != http.StatusNoContent {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (c *Client) doRaw(ctx context.Context, method, path, contentType, accept string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	return c.HTTPClient.Do(req)
}

// Ready checks server readiness and returns the report even on HTTP 503.
func (c *Client) Ready(ctx context.Context) (api.ReadinessResponse, error) {
	return c.GetReadiness(ctx)
}

// UploadAsset sends bytes through the Nexus-compatible data plane.
func (c *Client) UploadAsset(ctx context.Context, repoName, relPath string, body io.Reader, contentType string) error {
	resp, err := c.doRaw(ctx, http.MethodPut, assetPath(repoName, relPath), contentType, "", body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("upload failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// DownloadAsset streams data-plane bytes to dst.
func (c *Client) DownloadAsset(ctx context.Context, repoName, relPath string, dst io.Writer) error {
	resp, err := c.doRaw(ctx, http.MethodGet, assetPath(repoName, relPath), "", "", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("download failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	_, err = io.Copy(dst, resp.Body)
	return err
}

func assetPath(repoName, relPath string) string {
	parts := strings.Split(strings.TrimLeft(relPath, "/"), "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return "/repository/" + url.PathEscape(repoName) + "/" + strings.Join(parts, "/")
}
