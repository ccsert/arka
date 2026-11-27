package pypi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type projectFile struct {
	Filename string `json:"filename"`
	URL      string `json:"url"`
	Uploaded string `json:"upload-time,omitempty"`
	Hashes   struct {
		SHA256 string `json:"sha256,omitempty"`
	} `json:"hashes"`
	RequiresPython string          `json:"requires-python,omitempty"`
	Yanked         json.RawMessage `json:"yanked,omitempty"`
}

func projectIndexOptions(project string, repo domain.Repository) (string, spi.ProxyCacheOptions) {
	remote := "simple/" + project + "/"
	origin := ""
	if repo.Upstream != nil {
		origin = strings.TrimRight(repo.Upstream.URL, "/") + "/"
	}
	return fmt.Sprintf("simple/%s/.arka-pep691-%x", project, sha256.Sum256([]byte(origin+remote))), spi.ProxyCacheOptions{Mutable: true, MaxBytes: 16 << 20, ContentType: "application/json", UpstreamPaths: []string{remote}, Headers: http.Header{"Accept": {"application/vnd.pypi.simple.v1+json"}}}
}

func decodeProject(raw []byte) ([]projectFile, error) {
	var catalog struct {
		Files []projectFile `json:"files"`
	}
	if json.Unmarshal(raw, &catalog) != nil || catalog.Files == nil {
		return nil, domain.UpstreamError("minimum release age requires a PEP 691 JSON project index with PEP 700 upload-time; HTML indexes cannot verify release times", nil)
	}
	return catalog.Files, nil
}

func validFile(name string) bool {
	return name != "" && name != "." && name != ".." && path.Base(name) == name && !strings.ContainsAny(name, "\\\r\n?#")
}
func filePath(project, name string) string { return "packages/" + project + "/upstream/" + name }

func releaseFile(ctx context.Context, rt spi.Runtime, repo domain.Repository, cleanPath string, age core.ReleaseAge) (projectFile, error) {
	project := extractProjectFromAssetPath(cleanPath)
	var empty projectFile
	if !isValidNormalizedName(project) {
		return empty, age.Check(cleanPath, time.Time{}, 403)
	}
	key, opts := projectIndexOptions(project, repo)
	raw, err := spi.ReadProxyAsset(core.ReleaseEvidenceContext(ctx), rt, repo, key, opts)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return empty, age.Check(cleanPath, time.Time{}, 403)
		}
		return empty, err
	}
	files, err := decodeProject(raw)
	if err != nil {
		return empty, err
	}
	var match *projectFile
	for _, f := range files {
		if validFile(f.Filename) && f.Filename == path.Base(cleanPath) {
			if match != nil {
				return empty, domain.UpstreamError("ambiguous upstream file name", nil)
			}
			match = &f
		}
	}
	if match == nil || match.URL == "" {
		return empty, age.Check(cleanPath, time.Time{}, 403)
	}
	published, _ := time.Parse(time.RFC3339Nano, match.Uploaded)
	return *match, age.Check(cleanPath, published, 403)
}

func fileFetch(rt spi.Runtime, project string, f projectFile) func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error) {
	return func(ctx context.Context, repo domain.Repository, resource string) (*spi.UpstreamResponse, error) {
		ref, err := url.Parse(f.URL)
		if err != nil {
			return nil, domain.UpstreamError("invalid upstream file reference", err)
		}
		ref.Fragment = ""
		base := "simple/" + project + "/"
		return spi.FetchPackageUpstream(ctx, rt, repo, base, spi.UpstreamFetchOptions{Reference: ref.String(), ResourcePath: resource})
	}
}

func matureLinks(raw []byte, repoName, project string, age core.ReleaseAge) ([]simpleLink, error) {
	files, err := decodeProject(raw)
	if err != nil {
		return nil, err
	}
	var links []simpleLink
	for _, f := range files {
		stamp, _ := time.Parse(time.RFC3339Nano, f.Uploaded)
		if !validFile(f.Filename) || f.URL == "" || age.Check(f.Filename, stamp, 403) != nil {
			continue
		}
		href := "/repository/" + repoName + "/packages/" + project + "/upstream/" + url.PathEscape(f.Filename)
		links = append(links, simpleLink{filename: f.Filename, href: href, sha256: f.Hashes.SHA256, requiresPython: f.RequiresPython, yanked: f.Yanked})
	}
	return links, nil
}
