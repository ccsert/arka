package pypi

import (
	"context"
	"encoding/json"
	"net/url"
	"path"
	"strconv"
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
	missing := func() error {
		if age.Minutes == 0 {
			return domain.NotFound("file not advertised by PyPI project")
		}
		return age.Check(cleanPath, time.Time{}, 403)
	}
	if !isValidNormalizedName(project) {
		return empty, missing()
	}
	key, opts, err := indexOptions(rt, repo, project, age.Minutes != 0)
	if err != nil {
		return empty, err
	}
	evidence := core.WithProxyResourcePath(core.ReleaseEvidenceContext(ctx), key, simpleIndexPath(project))
	raw, err := spi.ReadProxyAsset(evidence, rt, repo, key, opts)
	if err != nil {
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return empty, missing()
		}
		return empty, err
	}
	base := ""
	if repo.Upstream != nil {
		base = strings.TrimRight(repo.Upstream.URL, "/") + "/" + opts.UpstreamPaths[0]
	}
	files, err := parseProjectIndex(raw, base, age.Minutes != 0)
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
		return empty, missing()
	}
	published, _ := time.Parse(time.RFC3339Nano, match.Uploaded)
	if age.Minutes != 0 {
		published, err = core.ObserveReleaseTime(ctx, rt, repo, cleanPath, published)
		if err != nil {
			return empty, err
		}
	}
	return *match, age.Check(cleanPath, published, 403)
}

func fileFetch(rt spi.Runtime, project string, f projectFile) func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error) {
	return func(ctx context.Context, repo domain.Repository, resource string) (*spi.UpstreamResponse, error) {
		ref, err := url.Parse(f.URL)
		if err != nil {
			return nil, domain.UpstreamError("invalid upstream file reference", err)
		}
		ref.Fragment = ""
		base, err := remoteIndexPath(core.PolicyFor(rt, repo).RemoteIndexPath, project)
		if err != nil {
			return nil, err
		}
		return spi.FetchPackageUpstream(ctx, rt, repo, base, spi.UpstreamFetchOptions{Reference: ref.String(), ResourcePath: resource})
	}
}

func matureLinks(raw []byte, repoName, project string, age core.ReleaseAge) ([]simpleLink, time.Time, error) {
	files, err := parseProjectIndex(raw, "", age.Minutes != 0)
	if err != nil {
		return nil, time.Time{}, err
	}
	var links []simpleLink
	var nextRelease time.Time
	for _, f := range files {
		stamp, _ := time.Parse(time.RFC3339Nano, f.Uploaded)
		if !validFile(f.Filename) || f.URL == "" {
			continue
		}
		if age.Check(f.Filename, stamp, 403) != nil {
			if !stamp.IsZero() && age.Minutes > 0 && int64(age.Minutes) <= int64((1<<63-1)/time.Minute) {
				nextRelease = earlierDeadline(nextRelease, stamp.Add(time.Duration(age.Minutes)*time.Minute))
			}
			continue
		}
		href := "/repository/" + repoName + "/packages/" + project + "/upstream/" + url.PathEscape(f.Filename)
		links = append(links, simpleLink{filename: f.Filename, href: href, sha256: f.Hashes.SHA256, requiresPython: f.RequiresPython, yanked: f.Yanked})
	}
	return links, nextRelease, nil
}

type gatedLinks struct {
	links    []simpleLink
	revision string
	until    time.Time
}

func earlierDeadline(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}

// The upstream source has already passed proxy freshness, access, and download
// checks. Cache the filtered links only until the next file can mature.
func (d *Driver) gatedIndex(ctx, inputCtx context.Context, rt spi.Runtime, repoName string, m spi.MetadataMember, asset domain.Asset, project string, age core.ReleaseAge) (gatedLinks, error) {
	rev := spi.NewMetadataRevision(m.Repository, "pypi-gated-index")
	rev.Add(repoName, project, strconv.Itoa(age.Minutes))
	rev.Asset(asset)
	catalogKey, policyExpiry, cacheable := spi.MetadataCatalogCacheKey(ctx, rev)
	build := func() (gatedLinks, int, time.Time, error) {
		raw, err := spi.ReadMetadataInput(inputCtx, rt, m.Repository, asset, 16<<20)
		if err != nil {
			return gatedLinks{}, 0, time.Time{}, err
		}
		links, next, err := matureLinks(raw, repoName, project, age)
		if err != nil {
			return gatedLinks{}, 0, time.Time{}, err
		}
		paths := make([]string, len(links))
		for i, link := range links {
			paths[i] = filePath(project, link.filename)
		}
		visible, err := m.ProxyEntriesVisible(ctx, rt, paths)
		if err != nil {
			return gatedLinks{}, 0, time.Time{}, err
		}
		visibleRevision := spi.NewMetadataRevision(m.Repository, "pypi-gated-links")
		visibleRevision.Add(rev.Key())
		kept := make([]simpleLink, 0, len(links))
		for i, link := range links {
			if visible[i] {
				kept = append(kept, link)
				visibleRevision.Add(link.filename)
			}
		}
		return gatedLinks{kept, visibleRevision.Key(), next}, len(raw) + len(kept)*192, earlierDeadline(next, policyExpiry), nil
	}
	if cacheable {
		return d.gated.GetExpiring(ctx, catalogKey, build)
	}
	value, _, _, err := build()
	return value, err
}
