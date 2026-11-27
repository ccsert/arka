package pypi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func remoteIndexPath(setting, project string) (string, error) {
	if setting == "" {
		setting = "simple"
	}
	if strings.ContainsAny(setting, "?#%:\\") || strings.HasPrefix(setting, "//") {
		return "", domain.InvalidInput("remoteIndexPath must be a repository-relative directory")
	}
	root := strings.Trim(setting, "/")
	if root != "" {
		for _, segment := range strings.Split(root, "/") {
			if segment == "" || segment == "." || segment == ".." {
				return "", domain.InvalidInput("invalid remoteIndexPath directory")
			}
		}
		root += "/"
	}
	if project != "" {
		root += project + "/"
	}
	return root, nil
}

func simpleIndexPath(project string) string {
	if project == "" {
		return "simple/"
	}
	return "simple/" + project + "/"
}

func indexOptions(rt spi.Runtime, repo domain.Repository, project string, requireJSON bool) (string, spi.ProxyCacheOptions, error) {
	settings := core.PolicyFor(rt, repo)
	remote, err := remoteIndexPath(settings.RemoteIndexPath, project)
	if err != nil {
		return "", spi.ProxyCacheOptions{}, err
	}
	origin := ""
	if repo.Upstream != nil {
		origin = strings.TrimRight(repo.Upstream.URL, "/") + "/"
	}
	canonical := simpleIndexPath(project)
	key := canonical
	if requireJSON || settings.RemoteIndexPath != "" {
		key += fmt.Sprintf(".arka-index-%x", sha256.Sum256([]byte(fmt.Sprintf("%t %s", requireJSON, origin+remote))))
	}
	opts := spi.ProxyCacheOptions{Mutable: true, MaxBytes: 16 << 20, UpstreamPaths: []string{remote}, ContentType: "text/html"}
	opts.Fetch = func(ctx context.Context, repo domain.Repository, p string) (*spi.UpstreamResponse, error) {
		var up *spi.UpstreamResponse
		var err error
		if _, ok := rt.(interface {
			FetchUpstreamWithOptions(context.Context, domain.Repository, string, spi.UpstreamFetchOptions) (*spi.UpstreamResponse, error)
		}); ok {
			accept := "text/html"
			if requireJSON {
				accept = "application/vnd.pypi.simple.v1+json"
			}
			up, err = spi.FetchPackageUpstream(ctx, rt, repo, p, spi.UpstreamFetchOptions{ResourcePath: canonical, Headers: http.Header{"Accept": {accept}}})
		} else {
			up, err = rt.FetchUpstream(ctx, repo, p)
		}
		if err != nil || up.StatusCode != 200 || project == "" {
			return up, err
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, opts.MaxBytes+1))
		up.Body.Close()
		if err != nil || int64(len(raw)) > opts.MaxBytes {
			return nil, domain.UpstreamError("failed to read bounded PyPI index", err)
		}
		base := up.URL
		if base == "" {
			base = origin + p
		}
		files, err := parseProjectIndex(raw, base, requireJSON)
		if err != nil {
			return nil, err
		}
		converted, err := json.Marshal(struct {
			Files []projectFile `json:"files"`
		}{files})
		if err != nil {
			return nil, err
		}
		up.ContentType = "application/vnd.pypi.simple.v1+json"
		up.Body = io.NopCloser(bytes.NewReader(converted))
		return up, nil
	}
	return key, opts, nil
}

// Existing HTML cache entries can also be read while egress is blocked.
func parseProjectIndex(raw []byte, base string, requireJSON bool) ([]projectFile, error) {
	var files []projectFile
	if requireJSON || bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		var err error
		files, err = decodeProject(raw)
		if err != nil {
			return nil, err
		}
	} else {
		files = make([]projectFile, 0)
		for _, match := range anchorRe.FindAllStringSubmatch(string(raw), -1) {
			files = append(files, projectFile{Filename: html.UnescapeString(strings.TrimSpace(match[2])), URL: html.UnescapeString(match[1])})
		}
	}
	for i := range files {
		f := &files[i]
		if f.URL == "" {
			continue
		}
		u, err := url.Parse(spi.ResolveUpstreamReference(base, f.URL))
		if err != nil || u.User != nil || u.Opaque != "" || (u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
			f.URL = ""
			continue
		}
		if f.Hashes.SHA256 == "" {
			if digest, ok := strings.CutPrefix(u.Fragment, "sha256="); ok {
				f.Hashes.SHA256 = digest
			}
		}
		u.Fragment = ""
		f.URL = u.String()
	}
	return files, nil
}
