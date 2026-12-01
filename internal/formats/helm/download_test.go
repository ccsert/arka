package helm

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestProxyChartDownloadUsesIndexedSubdirectory(t *testing.T) {
	rt := newMockRuntime()
	repo := domain.Repository{
		ID: domain.NewRepoID(), Type: domain.RepoTypeProxy,
		Upstream: &domain.UpstreamConfig{URL: "https://charts.example.com/helm/stable"},
	}
	chart := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\n")
	var attempted []string
	rt.repoUpstream[repo.ID] = map[string]func() (*spi.UpstreamResponse, error){
		"index.yaml": upstreamIndex(chart, "release", "./packages/2026/mirror-widget.tgz?download=1"),
		"helm/stable/packages/2026/mirror-widget.tgz?download=1": func() (*spi.UpstreamResponse, error) {
			attempted = append(attempted, "indexed")
			return upstreamBody(http.StatusOK, chart), nil
		},
		testChartPath: func() (*spi.UpstreamResponse, error) {
			attempted = append(attempted, "guessed")
			return upstreamBody(http.StatusOK, []byte("different archive")), nil
		},
	}

	idx := indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "index.yaml"}, "")
	urls := parseIndexYAML(idx.Body.Bytes())["widget"]
	if idx.Code != http.StatusOK || len(urls) != 1 || len(urls[0].URLs) != 1 || urls[0].URLs[0] != testChartPath {
		t.Fatalf("proxy index = %d %s", idx.Code, idx.Body.String())
	}
	// A fresh driver can recover the original reference from the cached upstream index.
	dl := indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: urls[0].URLs[0]}, "")
	if dl.Code != http.StatusOK || !bytes.Equal(dl.Body.Bytes(), chart) || strings.Join(attempted, ",") != "indexed" {
		t.Fatalf("download = %d, attempted %v, body %q", dl.Code, attempted, dl.Body.String())
	}
	// Downloads from an older index still work when it exposed the upstream basename.
	dl = indexResponse(New(), rt, spi.ProtocolRequest{Repository: repo, RelPath: "charts/mirror-widget.tgz"}, "")
	if dl.Code != http.StatusOK || !bytes.Equal(dl.Body.Bytes(), chart) {
		t.Fatalf("legacy path download = %d %q", dl.Code, dl.Body.String())
	}
}

func TestGroupChartDownloadFollowsIndexWinnerAndFallsBackInOrder(t *testing.T) {
	primary := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: primary\n")
	different := buildChartTgz(t, "widget", "name: widget\nversion: 1.2.3\ndescription: different\n")
	for _, tc := range []struct {
		name          string
		primaryStatus int
		digest        bool
		secondary     []byte
		wantStatus    int
		wantArchive   []byte
		wantAttempts  string
	}{
		{"first advertised member wins", http.StatusOK, true, different, http.StatusOK, primary, "primary"},
		{"missing first chart falls back to matching bytes", http.StatusNotFound, true, primary, http.StatusOK, primary, "primary,secondary"},
		{"unavailable first chart falls back without digest", http.StatusServiceUnavailable, false, different, http.StatusOK, different, "primary,secondary"},
		{"different digest cannot satisfy the group index", http.StatusNotFound, true, different, http.StatusNotFound, nil, "primary,unlisted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newMockRuntime()
			group := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeGroup}
			unlisted := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			first := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			second := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy}
			rt.groupMap[group.ID] = []domain.Repository{unlisted, first, second}

			var primaryDigest []byte
			if tc.digest {
				primaryDigest = primary
			}
			var attempted []string
			download := func(label string, status int, body []byte) func() (*spi.UpstreamResponse, error) {
				return func() (*spi.UpstreamResponse, error) {
					attempted = append(attempted, label)
					return upstreamBody(status, body), nil
				}
			}
			rt.repoUpstream[unlisted.ID] = map[string]func() (*spi.UpstreamResponse, error){
				testChartPath: download("unlisted", http.StatusOK, different),
			}
			rt.repoUpstream[first.ID] = map[string]func() (*spi.UpstreamResponse, error){
				"index.yaml":     upstreamIndex(primaryDigest, "first metadata", "v1/primary.tgz"),
				"v1/primary.tgz": download("primary", tc.primaryStatus, primary),
				testChartPath:    download("guessed first", http.StatusOK, different),
			}
			rt.repoUpstream[second.ID] = map[string]func() (*spi.UpstreamResponse, error){
				"index.yaml":       upstreamIndex(tc.secondary, "second metadata", "https://cdn.example.com/v2/secondary.tgz"),
				"v2/secondary.tgz": download("secondary", http.StatusOK, tc.secondary),
			}
			d := New()
			idx := indexResponse(d, rt, spi.ProtocolRequest{Repository: group, RelPath: "index.yaml"}, "")
			entries := parseIndexYAML(idx.Body.Bytes())["widget"]
			if idx.Code != http.StatusOK || len(entries) != 1 || entries[0].Description != "first metadata" || len(entries[0].URLs) != 1 {
				t.Fatalf("group index = %d %s", idx.Code, idx.Body.String())
			}

			dl := indexResponse(d, rt, spi.ProtocolRequest{Repository: group, RelPath: entries[0].URLs[0]}, "")
			if dl.Code != tc.wantStatus || strings.Join(attempted, ",") != tc.wantAttempts {
				t.Fatalf("download = %d, attempted %v, body %q", dl.Code, attempted, dl.Body.String())
			}
			if tc.wantArchive != nil && !bytes.Equal(dl.Body.Bytes(), tc.wantArchive) {
				t.Fatal("download did not match the expected member's bytes")
			}
		})
	}
}

func upstreamIndex(digestBody []byte, description, reference string) func() (*spi.UpstreamResponse, error) {
	var digest string
	if digestBody != nil {
		digest = fmt.Sprintf("%x", sha256.Sum256(digestBody))
	}
	yaml := fmt.Sprintf("apiVersion: v1\nentries:\n  widget:\n  - description: %s\n    digest: %s\n    version: 1.2.3\n    urls:\n    - %q\n", description, digest, reference)
	return func() (*spi.UpstreamResponse, error) {
		return upstreamBody(http.StatusOK, []byte(yaml)), nil
	}
}

func upstreamBody(status int, body []byte) *spi.UpstreamResponse {
	return &spi.UpstreamResponse{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body))}
}
