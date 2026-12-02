// Package sourcehttp contains outbound HTTP helpers for migration source adapters.
package sourcehttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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

var errUnsafeRedirect = errors.New("migration asset redirect requires HTTPS and a public address outside loopback")

func Client(download bool) *http.Client {
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.ResponseHeaderTimeout = 30 * time.Second
	direct.Proxy = sourceProxy
	normalDial := direct.DialContext
	if normalDial == nil {
		normalDial = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	}
	direct.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return dialSource(ctx, network, address, normalDial)
	}
	c := &http.Client{
		Transport: direct,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || !validURL(req.URL) {
				return http.ErrUseLastResponse
			}
			if !SameOrigin(req.URL, via[0].URL) || !SameOrigin(req.URL, via[len(via)-1].URL) {
				if !download {
					return http.ErrUseLastResponse
				}
				if req.URL.Scheme != "https" && (!loopbackHost(req.URL.Hostname()) || !loopbackHost(via[0].URL.Hostname())) {
					return errUnsafeRedirect
				}
				req.Header.Del("Authorization")
				req.Header.Del("X-JFrog-Art-Api")
				req.Header.Del("Referer")
			}
			return nil
		},
	}
	if download {
		public := direct.Clone()
		public.Proxy = nil
		public.DialContext = dialPublic
		c.Transport = &assetTransport{direct: direct, public: public, timeout: time.Minute}
	} else {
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

func RequireSecureCredentials(u *url.URL) error {
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHost(u.Hostname())) {
		return domain.InvalidInput("migration source credentials require HTTPS outside loopback")
	}
	return nil
}

func ApplyAuth(req *http.Request, src domain.MigrationSource) error {
	if src.BearerToken == "" && src.Username == "" {
		return nil
	}
	if err := RequireSecureCredentials(req.URL); err != nil {
		return err
	}
	if src.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+src.BearerToken)
	} else {
		req.SetBasicAuth(src.Username, src.Password)
	}
	return nil
}

func Do(c *http.Client, req *http.Request, operation string) (*http.Response, error) {
	if _, ok := c.Transport.(*assetTransport); ok {
		req = req.WithContext(context.WithValue(req.Context(), sourceOriginKey{}, req.URL))
	}
	resp, err := c.Do(req)
	if err != nil {
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		if errors.Is(err, errUnsafeRedirect) {
			return nil, domain.UpstreamError(errUnsafeRedirect.Error(), nil)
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

const (
	maxJSONResponseBytes = 16 << 20
	DeepInventoryLimit   = 32 << 20
)

func Decode(resp *http.Response, operation string, out any) error {
	return DecodeLimited(resp, operation, out, maxJSONResponseBytes)
}

func DecodeLimited(resp *http.Response, operation string, out any, limit int64) error {
	defer resp.Body.Close()
	if err := Complete(resp, operation); err != nil || out == nil {
		return err
	}
	if resp.ContentLength > limit {
		return oversizedJSON(operation, limit)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return domain.UpstreamError("read "+operation+" JSON response", err)
	}
	if int64(len(body)) > limit {
		return oversizedJSON(operation, limit)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return domain.UpstreamError("decode "+operation, err)
	}
	return nil
}

func oversizedJSON(operation string, limit int64) error {
	return domain.UpstreamError(fmt.Sprintf("%s JSON response exceeds the %d-byte limit", operation, limit), nil)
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
