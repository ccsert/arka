package ansible

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type collectionMetadata struct {
	Namespace    string            `json:"namespace"`
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Authors      []string          `json:"authors"`
	Description  string            `json:"description"`
	License      []string          `json:"license"`
	Dependencies map[string]string `json:"dependencies"`
	Tags         []string          `json:"tags"`
	Repository   string            `json:"repository"`
}

func storeArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, c *spi.Coordinate, body io.Reader, sha string, principal *domain.Principal) (domain.Asset, *spi.Coordinate, error) {
	f, _, cleanup, err := spi.SpoolPackage(body, spi.PackageArchiveLimit)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	defer cleanup()
	data, err := spi.GzipPackageFile(f, func(p string) bool { return p == "MANIFEST.json" })
	if err != nil {
		return domain.Asset{}, nil, err
	}
	var manifest struct {
		CollectionInfo collectionMetadata `json:"collection_info"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return domain.Asset{}, nil, domain.InvalidInput("collection requires a valid MANIFEST.json")
	}
	info := manifest.CollectionInfo
	if info.Dependencies == nil {
		info.Dependencies = map[string]string{}
	}
	actual := &spi.Coordinate{Namespace: info.Namespace, Name: info.Name, Version: info.Version}
	if !valid(actual) || (c != nil && identity(c) != identity(actual)) {
		return domain.Asset{}, nil, domain.InvalidInput("collection manifest identity differs from the archive path")
	}
	rel := artifactPath(actual)
	if principal != nil {
		ctx = spi.ProtocolAssetContext(ctx, rt, repo, rel)
		if err := rt.Authorize(ctx, *principal, repo, domain.PermWrite); err != nil {
			return domain.Asset{}, nil, err
		}
	}
	data, err = json.Marshal(info)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	asset, err := spi.StorePackageArchive(ctx, rt, repo, rel, archiveType, sha, f, actual, spi.PackageCompanion{Path: rel + ".json", ContentType: "application/json", Data: data})
	return asset, actual, err
}

type versionLink struct {
	Version string `json:"version"`
	Href    string `json:"href"`
}
type versionList struct {
	Meta struct {
		Count int `json:"count"`
	} `json:"meta"`
	Links map[string]string `json:"links"`
	Data  []versionLink     `json:"data"`
}

func (d *Driver) serveCollection(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, root string, list bool) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	out := versionList{Links: map[string]string{}, Data: []versionLink{}}
	seen := map[string]bool{}
	for _, member := range members {
		add := func(v string) error {
			if seen[v] || !spi.ValidPackageSemver(v) {
				return nil
			}
			candidate := *c
			candidate.Version = v
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, artifactPath(&candidate))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[v] = true
				return nil
			}
			if visible {
				seen[v] = true
				out.Data = append(out.Data, versionLink{Version: v, Href: root + "/" + versionPath(&candidate)})
			}
			return err
		}
		if member.Type == domain.RepoTypeProxy {
			err := walkProxyVersions(ctx, rt, member, collectionPath(c)+"versions/", add)
			if err != nil && !spi.PackageMemberMiss(err, req) && !domain.IsCode(err, domain.ErrCodeQuarantined) {
				return err
			}
			continue
		}
		err := spi.WalkRepositoryAssets(ctx, rt, member.ID, "artifacts/"+c.Namespace+"-"+c.Name+"-", func(a domain.Asset) error {
			p, coord, err := d.ParsePath(a.Path)
			if err != nil || p != artifactPath(coord) {
				return nil
			}
			return add(coord.Version)
		})
		if err != nil {
			return err
		}
	}
	slices.SortFunc(out.Data, func(a, b versionLink) int { return -spi.ComparePackageSemver(a.Version, b.Version) })
	out.Meta.Count = len(out.Data)
	if list {
		return spi.ServePackageJSON(w, r, "application/json", out)
	}
	if len(out.Data) == 0 {
		return domain.NotFound("Galaxy collection not found")
	}
	return spi.ServePackageJSON(w, r, "application/json", struct {
		Namespace      string      `json:"namespace"`
		Name           string      `json:"name"`
		HighestVersion versionLink `json:"highest_version"`
		VersionsURL    string      `json:"versions_url"`
	}{c.Namespace, c.Name, out.Data[0], root + "/" + collectionPath(c) + "versions/"})
}

// Galaxy follow-up requests vary only the pagination query on the same collection.
func walkProxyVersions(ctx context.Context, rt spi.Runtime, repo domain.Repository, base string, add func(string) error) error {
	target := base
	seen := map[string]bool{}
	for {
		if len(seen) == 100 || seen[target] {
			return domain.UpstreamError("Galaxy version pagination exceeds limits or repeats", nil)
		}
		seen[target] = true
		body, err := spi.ReadPackageMetadata(ctx, rt, repo, target)
		if err != nil {
			return err
		}
		var page versionList
		if json.Unmarshal(body, &page) != nil || page.Data == nil {
			return domain.UpstreamError("invalid Galaxy collection version list", nil)
		}
		for _, v := range page.Data {
			if err := add(v.Version); err != nil {
				return err
			}
		}
		next := page.Links["next"]
		if next == "" {
			return nil
		}
		u, err := url.Parse(next)
		if err != nil || (u.Path != "" && !strings.HasSuffix(u.Path, "/"+base) && u.Path != base) {
			return domain.UpstreamError("invalid Galaxy pagination link", nil)
		}
		query, err := paginationQuery(u.RawQuery)
		if err != nil {
			return err
		}
		target = base + "?" + query
	}
}

func paginationQuery(raw string) (string, error) {
	q, err := url.ParseQuery(raw)
	if err != nil || len(q) == 0 {
		return "", domain.UpstreamError("invalid Galaxy pagination query", nil)
	}
	for key, values := range q {
		if len(values) != 1 || (key != "limit" && key != "offset" && key != "page" && key != "page_size") {
			return "", domain.UpstreamError("invalid Galaxy pagination field", nil)
		}
		if _, err := strconv.ParseUint(values[0], 10, 32); err != nil {
			return "", domain.UpstreamError("invalid Galaxy pagination number", nil)
		}
	}
	return q.Encode(), nil
}

func serveVersion(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, root string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		target := artifactPath(c)
		asset, err := spi.CheckDownloadAllowed(ctx, rt, member, target)
		if member.Type == domain.RepoTypeProxy {
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				if spi.PackageMemberMiss(err, req) {
					continue
				}
				return err
			}
			raw, err := spi.ReadPackageMetadata(ctx, rt, member, versionPath(c))
			if spi.PackageMemberMiss(err, req) {
				continue
			}
			if err != nil {
				return err
			}
			var data map[string]json.RawMessage
			if json.Unmarshal(raw, &data) != nil || data == nil {
				return domain.UpstreamError("invalid Galaxy collection version", nil)
			}
			data["download_url"], _ = json.Marshal(root + "/" + target)
			data["href"], _ = json.Marshal(root + "/" + versionPath(c))
			return spi.ServePackageJSON(w, r, "application/json", data)
		}
		if spi.PackageMemberMiss(err, req) {
			continue
		}
		if err != nil {
			return err
		}
		meta, err := spi.ReadStoredPackageMetadata(ctx, rt, member, target+".json")
		if err != nil {
			return err
		}
		return spi.ServePackageJSON(w, r, "application/json", map[string]any{
			"version": c.Version, "namespace": map[string]string{"name": c.Namespace}, "collection": map[string]string{"name": c.Name},
			"href": root + "/" + versionPath(c), "download_url": root + "/" + target,
			"artifact": map[string]any{"filename": path.Base(target), "sha256": asset.SHA256, "size": asset.SizeBytes}, "metadata": json.RawMessage(meta),
		})
	}
	return domain.NotFound("Galaxy collection version not found")
}

func downloadOptions(rt spi.Runtime, c *spi.Coordinate) spi.ProxyCacheOptions {
	opts := spi.ProxyCacheOptions{Coordinate: c, ContentType: archiveType}
	if _, ok := rt.(spi.SmartProxyRuntime); !ok {
		return opts
	}
	opts.Fetch = func(ctx context.Context, repo domain.Repository, p string) (*spi.UpstreamResponse, error) {
		up, err := rt.FetchUpstream(ctx, repo, p)
		if err != nil || (up.StatusCode != http.StatusNotFound && up.StatusCode != http.StatusGone) {
			return up, err
		}
		raw, err := spi.ReadPackageMetadata(ctx, rt, repo, versionPath(c))
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return up, nil
		}
		up.Body.Close()
		if err != nil {
			return nil, err
		}
		var detail struct {
			DownloadURL string `json:"download_url"`
			Artifact    struct {
				SHA256 string `json:"sha256"`
			} `json:"artifact"`
		}
		if json.Unmarshal(raw, &detail) != nil || strings.TrimSpace(detail.DownloadURL) == "" {
			return nil, domain.UpstreamError("Galaxy version lacks a download URL", nil)
		}
		up, err = spi.FetchPackageUpstream(ctx, rt, repo, versionPath(c), spi.UpstreamFetchOptions{ResourcePath: p, Reference: detail.DownloadURL})
		if err == nil {
			up.ExpectedSHA256 = detail.Artifact.SHA256
		}
		return up, err
	}
	return opts
}
