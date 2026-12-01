package helm

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type revalidatingIndexRuntime struct {
	*mockRuntime
	finalURL   string
	validators []string
}

func (rt *revalidatingIndexRuntime) FetchUpstreamWithOptions(_ context.Context, _ domain.Repository, _ string, opts spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error) {
	rt.validators = append(rt.validators, opts.IfNoneMatch)
	if opts.IfNoneMatch != "" {
		res := upstreamBody(http.StatusNotModified, nil)
		res.URL = rt.finalURL
		return res, nil
	}
	res := upstreamBody(http.StatusOK, []byte("entries: {}\n# new body\n"))
	res.URL, res.ETag = rt.finalURL, `"new"`
	return res, nil
}

func TestIndexRevalidationRequiresFreshBodyWhenRedirectChanges(t *testing.T) {
	repo := domain.Repository{ID: domain.NewRepoID(), Type: domain.RepoTypeProxy,
		Upstream: &domain.UpstreamConfig{URL: "https://charts.example.com/stable"}}
	for _, tc := range []struct {
		name, cachedLine, final string
		wantStatus              int
	}{
		{"stable direct origin", indexOriginPrefix + "https://charts.example.com/stable/index.yaml", "https://charts.example.com/stable/index.yaml", http.StatusNotModified},
		{"stable redirected origin", indexOriginPrefix + "https://charts.example.com/stable/other-index.yaml", "https://charts.example.com/stable/other-index.yaml", http.StatusNotModified},
		{"redirected to another directory", indexOriginPrefix + "https://charts.example.com/older/index.yaml", "https://charts.example.com/newer/index.yaml?secret=hidden", http.StatusOK},
		{"redirect removed within the same directory", indexOriginPrefix + "https://charts.example.com/stable/other-index.yaml", "https://charts.example.com/stable/index.yaml", http.StatusOK},
		{"legacy directory does not verify a filename", indexBasePrefix + "https://charts.example.com/stable/", "https://charts.example.com/stable/index.yaml", http.StatusOK},
		{"query removed from the final address", indexOriginPrefix + queryOriginMarker + "https://charts.example.com/stable/index.yaml", "https://charts.example.com/stable/index.yaml", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := &revalidatingIndexRuntime{mockRuntime: newMockRuntime(), finalURL: tc.final}
			_, err := rt.PutAsset(t.Context(), spi.PutAssetRequest{Repository: repo, RelPath: "index.yaml",
				UpstreamETag: `"old"`, Body: strings.NewReader(fmt.Sprintf("%s\nentries: {}\n# old body\n", tc.cachedLine))})
			if err != nil {
				t.Fatal(err)
			}
			res, err := fetchProxyIndex(t.Context(), rt, repo, "index.yaml")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != tc.wantStatus {
				t.Fatalf("revalidation status = %d", res.StatusCode)
			}
			wantValidators := []string{`"old"`}
			if tc.wantStatus == http.StatusOK {
				wantValidators = append(wantValidators, "")
				asset, err := spi.StoreProxyResponse(t.Context(), rt, repo, "index.yaml", spi.ProxyCacheOptions{}, res)
				if err != nil {
					t.Fatal(err)
				}
				body := string(rt.assets[repo.ID]["index.yaml"].data)
				wantOrigin, wantHadQuery := cleanIndexURL(tc.final)
				origin, hadQuery := cachedIndexOrigin(body)
				if asset.UpstreamETag != `"new"` || origin != wantOrigin || hadQuery != wantHadQuery || cachedIndexBase(body) != indexBase(tc.final) ||
					!strings.Contains(body, "# new body") || strings.Contains(body, "secret=") {
					t.Fatal("the new sanitized base was not stored with the new response body")
				}
			}
			if !slices.Equal(rt.validators, wantValidators) {
				t.Fatalf("request validators = %v, want %v", rt.validators, wantValidators)
			}
		})
	}
}
