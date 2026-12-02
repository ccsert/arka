// Package sourcehttp contains outbound HTTP helpers for migration source adapters.
package sourcehttp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func BaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !validURL(u) || u.RawQuery != "" || u.ForceQuery {
		return nil, domain.InvalidInput("migration source requires an HTTP or HTTPS base URL")
	}
	return u, nil
}

func validURL(u *url.URL) bool {
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func SameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

func Client(download bool) *http.Client {
	c := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || !validURL(req.URL) {
				return http.ErrUseLastResponse
			}
			if !SameOrigin(req.URL, via[0].URL) || !SameOrigin(req.URL, via[len(via)-1].URL) {
				if !download || (via[0].URL.Scheme == "https" && req.URL.Scheme != "https") {
					return http.ErrUseLastResponse
				}
				req.Header.Del("Authorization")
				req.Header.Del("X-JFrog-Art-Api")
				req.Header.Del("Referer")
			}
			return nil
		},
	}
	if !download {
		c.Timeout = time.Minute
	}
	return c
}

func DownloadURL(base *url.URL, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || !validURL(u) || !SameOrigin(base, u) {
		return nil, domain.InvalidInput("asset download URL must use the migration source origin")
	}
	return u, nil
}

func Request(ctx context.Context, endpoint, accept string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, domain.UpstreamError("invalid migration source request URL", nil)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	return req, nil
}

func ApplyAuth(req *http.Request, src domain.MigrationSource) {
	if src.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+src.BearerToken)
	} else if src.Username != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
}

func Do(c *http.Client, req *http.Request, operation string) (*http.Response, error) {
	resp, err := c.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		// A transport error can include a redirect URL with a signed query.
		return nil, domain.UpstreamError(operation+" request failed", nil)
	}
	return resp, nil
}

func Complete(resp *http.Response, operation string) error {
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" {
		return domain.UpstreamError(fmt.Sprintf("%s requires a complete response, received HTTP %d", operation, resp.StatusCode), nil)
	}
	return nil
}

func Decode(resp *http.Response, operation string, out any) error {
	defer resp.Body.Close()
	if err := Complete(resp, operation); err != nil || out == nil {
		return err
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(out); err != nil {
		return domain.UpstreamError("decode "+operation, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return domain.UpstreamError(operation+" returned trailing JSON content", nil)
	}
	return nil
}

// ValidPath rejects ambiguous, empty and traversal segments before escaping a registry path.
func ValidPath(path string) bool {
	if strings.ContainsAny(path, "\\\x00\r\n") {
		return false
	}
	for segment := range strings.SplitSeq(path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func EscapePath(path string) string {
	parts := strings.Split(path, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

// Includes uses an inclusive lower bound to tolerate timestamp ties and
// conservatively retains entries with no source timestamp.
func Includes(since, modified *time.Time) bool {
	return since == nil || modified == nil || modified.IsZero() || !modified.Before(*since)
}

func SHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
