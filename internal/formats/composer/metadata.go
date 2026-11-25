package composer

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxMetadataBytes = 32 << 20

type versionFields map[string]json.RawMessage

type packageMetadata struct {
	Packages map[string][]versionFields `json:"packages"`
	Minified string                     `json:"minified,omitempty"`
}

type distribution struct {
	Type string `json:"type"`
	URL  string `json:"url"`
	SHA1 string `json:"shasum"`
}

func rootManifest(repo domain.Repository) []byte {
	body, _ := json.Marshal(struct {
		Packages    map[string]struct{} `json:"packages"`
		MetadataURL string              `json:"metadata-url"`
	}{map[string]struct{}{}, repositoryURL("", repo) + "/p2/%package%.json"})
	return body
}

func localVersions(ctx context.Context, rt spi.Runtime, repo domain.Repository, project string) (map[string][]versionFields, error) {
	prefix := "dists/"
	if project != "" {
		prefix += project + "/"
	}
	packages := make(map[string][]versionFields)
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		_, coord, err := New().ParsePath(asset.Path)
		if err != nil || coord == nil || !strings.HasPrefix(asset.Path, prefix) {
			return nil
		}
		loaded, body, err := rt.GetAsset(ctx, repo, asset.Path)
		if err != nil {
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				return nil
			}
			return err
		}
		err = withArchive(body, func(_ *os.File, meta manifest) error {
			meta.Version = coord.Version
			raw, err := json.Marshal(meta)
			if err != nil {
				return err
			}
			var fields versionFields
			if err := json.Unmarshal(raw, &fields); err != nil {
				return err
			}
			fields["dist"], _ = json.Marshal(distribution{"zip", distPath(coord), loaded.SHA1})
			packages[meta.Name] = append(packages[meta.Name], fields)
			return nil
		})
		body.Close()
		return err
	})
	if err != nil {
		return nil, err
	}
	return packages, nil
}

func renderPackage(project string, entries []versionFields) ([]byte, error) {
	output := make([]versionFields, 0, len(entries))
	var previous versionFields
	for _, entry := range entries {
		delta := make(versionFields)
		for key, val := range entry {
			if !bytes.Equal(previous[key], val) {
				delta[key] = val
			}
		}
		for key := range previous {
			if _, ok := entry[key]; !ok {
				delta[key] = json.RawMessage(`"__unset"`)
			}
		}
		output = append(output, delta)
		previous = entry
	}
	return json.Marshal(packageMetadata{map[string][]versionFields{project: output}, "composer/2.0"})
}

func proxyVersions(ctx context.Context, rt spi.Runtime, repo domain.Repository, project string, dev bool) ([]versionFields, error) {
	path := "p2/" + project
	if dev {
		path += "~dev"
	}
	raw, err := spi.ReadProxyAsset(ctx, rt, repo, path+".json", spi.ProxyCacheOptions{Mutable: true, MaxBytes: maxMetadataBytes})
	if err != nil {
		return nil, err
	}
	var metadata packageMetadata
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return nil, domain.UpstreamError("invalid Composer metadata", err)
	}
	entries := metadata.Packages[project]
	if metadata.Minified == "composer/2.0" {
		current := versionFields{}
		for i, delta := range entries {
			for key, value := range delta {
				if string(value) == `"__unset"` {
					delete(current, key)
				} else {
					current[key] = value
				}
			}
			entries[i] = maps.Clone(current)
		}
	}
	return entries, nil
}

func isDev(version string) bool {
	version = strings.ToLower(version)
	return strings.HasPrefix(version, "dev-") || strings.HasSuffix(version, "-dev")
}

func serveMetadata(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, clean string) error {
	ctx := r.Context()
	if clean == "packages.json" {
		if req.Repository.Type == domain.RepoTypeProxy {
			_, err := spi.ReadProxyAsset(ctx, rt, req.Repository, clean, spi.ProxyCacheOptions{Mutable: true, MaxBytes: maxMetadataBytes})
			if err != nil {
				return err
			}
		}
		serveBytes(w, r, "application/json", rootManifest(req.Repository))
		return nil
	}
	if !strings.HasPrefix(clean, "p2/") || !strings.HasSuffix(clean, ".json") {
		return domain.NotFound("Composer metadata not found")
	}
	project := strings.TrimSuffix(strings.TrimPrefix(clean, "p2/"), ".json")
	dev := strings.HasSuffix(project, "~dev")
	project = strings.TrimSuffix(project, "~dev")
	vendor, name, ok := strings.Cut(project, "/")
	if !ok || !validPackage(vendor, name) {
		return domain.NotFound("Composer package not found")
	}
	repos, err := memberRepositories(ctx, rt, req)
	if err != nil {
		return err
	}
	var entries []versionFields
	seen := make(map[string]bool)
	for _, repo := range repos {
		var versions []versionFields
		if repo.Type == domain.RepoTypeProxy {
			versions, err = proxyVersions(ctx, rt, repo, project, dev)
		} else {
			var packages map[string][]versionFields
			packages, err = localVersions(ctx, rt, repo, project)
			versions = packages[project]
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
		for _, entry := range versions {
			version := fieldString(entry["version"])
			if !validVersion(version) || seen[version] || (repo.Type != domain.RepoTypeProxy && isDev(version) != dev) {
				continue
			}
			seen[version] = true
			var dist distribution
			if json.Unmarshal(entry["dist"], &dist) == nil && dist.Type == "zip" && dist.URL != "" {
				entry["dist"] = relocatedDist(entry["dist"], repositoryURL(req.BaseURL, req.Repository), vendor, name, version)
			}
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return domain.NotFound("Composer package metadata not found")
	}
	body, err := renderPackage(project, entries)
	if err != nil {
		return err
	}
	serveBytes(w, r, "application/json", body)
	return nil
}

func relocatedDist(raw json.RawMessage, repository, vendor, name, version string) json.RawMessage {
	var fields versionFields
	if err := json.Unmarshal(raw, &fields); err != nil {
		return raw
	}
	fields["url"], _ = json.Marshal(repository + "/dists/" + vendor + "/" + name + "/" + url.PathEscape(version) + ".zip")
	encoded, _ := json.Marshal(fields)
	return encoded
}

func fieldString(raw json.RawMessage) string {
	var val string
	_ = json.Unmarshal(raw, &val)
	return val
}

func memberRepositories(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest) ([]domain.Repository, error) {
	if req.Repository.Type == domain.RepoTypeGroup {
		return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
	}
	return []domain.Repository{req.Repository}, nil
}

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	var result spi.ReindexResult
	if repo.Type != domain.RepoTypeHosted {
		return result, domain.InvalidState("Composer reindex requires a hosted repository")
	}
	packages, err := localVersions(ctx, rt, repo, "")
	if err != nil {
		return result, err
	}
	put := func(path string, body []byte) error {
		_, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: path,
			ContentType: "application/json", Body: bytes.NewReader(body)})
		if err == nil {
			result.MetadataUpdated++
		}
		return err
	}
	if err := put("packages.json", rootManifest(repo)); err != nil {
		return result, err
	}
	for _, project := range slices.Sorted(maps.Keys(packages)) {
		entries := packages[project]
		stable, dev := make([]versionFields, 0, len(entries)), make([]versionFields, 0, len(entries))
		vendor, name, _ := strings.Cut(project, "/")
		for _, entry := range entries {
			version := fieldString(entry["version"])
			entry["dist"] = relocatedDist(entry["dist"], repositoryURL("", repo), vendor, name, version)
			if isDev(version) {
				dev = append(dev, entry)
			} else {
				stable = append(stable, entry)
			}
		}
		for _, index := range []struct {
			suffix string
			rows   []versionFields
		}{{".json", stable}, {"~dev.json", dev}} {
			if len(index.rows) == 0 && index.suffix == "~dev.json" {
				continue
			}
			body, err := renderPackage(project, index.rows)
			if err != nil {
				return result, err
			}
			if err := put("p2/"+project+index.suffix, body); err != nil {
				return result, err
			}
			result.ArtifactsIndexed += int64(len(index.rows))
		}
	}
	return result, nil
}
