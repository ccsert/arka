// Package client connects the registry job worker to an isolated scanner.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/scanner/wire"
)

type Client struct {
	url, token string
	http       *http.Client
}

func New(baseURL, token string) (*Client, error) {
	if baseURL == "" {
		return nil, nil
	}
	endpoint, err := url.Parse(baseURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		(endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		(endpoint.Path != "" && endpoint.Path != "/") {
		return nil, errors.New("ARKA_SCANNER_URL must be an HTTP(S) origin")
	}
	if len(token) < 16 || strings.ContainsAny(token, " \t\r\n") {
		return nil, errors.New("ARKA_SCANNER_TOKEN must contain at least 16 non-whitespace characters")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &Client{url: strings.TrimRight(baseURL, "/"), token: token, http: &http.Client{
		Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) Status(ctx context.Context) (st wire.Status, err error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+wire.StatusPath, nil)
	if err != nil {
		return st, err
	}
	err = c.send(req, &st, 64<<10)
	return st, err
}

func (c *Client) Scan(ctx context.Context, filename, sha string, body io.Reader) (result wire.Result, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+wire.ScanPath, body)
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Expect", "100-continue")
	req.Header.Set(wire.FilenameHeader, wire.InputName(filename))
	req.Header.Set(wire.DigestHeader, sha)
	err = c.send(req, &result, wire.MaxReplyBytes)
	return result, err
}

type responseError struct {
	status int
	delay  time.Duration
}

func (e responseError) Error() string {
	return fmt.Sprintf("scanner returned HTTP %d (%s)", e.status, http.StatusText(e.status))
}
func (e responseError) RetryAfter() time.Duration { return e.delay }

func (c *Client) send(req *http.Request, out any, limit int64) error {
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		delay, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return responseError{status: resp.StatusCode, delay: time.Duration(min(300, max(0, delay))) * time.Second}
	}
	reader := &io.LimitedReader{R: resp.Body, N: limit + 1}
	decoder := json.NewDecoder(reader)
	if err := decoder.Decode(out); err != nil {
		return fmt.Errorf("decode scanner response: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || reader.N == 0 {
		return errors.New("scanner response exceeded its limit or contains trailing data")
	}
	return nil
}
