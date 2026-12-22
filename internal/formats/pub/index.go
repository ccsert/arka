package pub

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type versionInfo struct {
	Version    string  `json:"version"`
	Pubspec    pubspec `json:"pubspec"`
	ArchiveURL string  `json:"archive_url"`
	SHA256     string  `json:"archive_sha256"`
	Published  string  `json:"published"`
}

type packageIndex struct {
	Name     string        `json:"name"`
	Latest   versionInfo   `json:"latest"`
	Versions []versionInfo `json:"versions"`
}

func compareNumber(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}

func compareVersion(a, b string) int {
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	a, pa, _ := strings.Cut(a, "-")
	b, pb, _ := strings.Cut(b, "-")
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		if result := compareNumber(x[i], y[i]); result != 0 {
			return result
		}
	}
	if pa == "" || pb == "" {
		return strings.Compare(pb, pa)
	}
	x, y = strings.Split(pa, "."), strings.Split(pb, ".")
	for i := range min(len(x), len(y)) {
		numA := strings.Trim(x[i], "0123456789") == ""
		numB := strings.Trim(y[i], "0123456789") == ""
		switch {
		case numA && numB:
			if result := compareNumber(x[i], y[i]); result != 0 {
				return result
			}
		case numA:
			return -1
		case numB:
			return 1
		default:
			if result := strings.Compare(x[i], y[i]); result != 0 {
				return result
			}
		}
	}
	return len(x) - len(y)
}

func readHostedVersion(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel string, coord *spi.Coordinate) (versionInfo, error) {
	asset, err := spi.CheckDownloadAllowed(ctx, rt, repo, rel)
	if err != nil {
		return versionInfo{}, err
	}
	data, err := spi.ReadStoredPackageMetadata(ctx, rt, repo, rel+".json")
	var value versionInfo
	if err == nil && json.Unmarshal(data, &value) == nil && value.SHA256 == asset.SHA256 && value.Version == coord.Version {
		return value, nil
	}
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return versionInfo{}, err
	}
	asset, body, err := spi.ReadAssetGuarded(ctx, rt, repo, rel)
	if err != nil {
		return versionInfo{}, err
	}
	defer body.Close()
	spec, err := specFromArchive(body)
	return versionInfo{Version: coord.Version, Pubspec: spec, SHA256: asset.SHA256, Published: asset.CreatedAt.UTC().Format(time.RFC3339Nano)}, err
}

func hostedVersions(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, visit func(domain.Asset, *spi.Coordinate, versionInfo) error) error {
	d := New()
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if !strings.HasPrefix(asset.Path, prefix) || !strings.HasSuffix(asset.Path, ".tar.gz") {
			return nil
		}
		_, coord, err := d.ParsePath(asset.Path)
		if err != nil || coord == nil || coord.Version == "" {
			return nil
		}
		item, err := readHostedVersion(ctx, rt, repo, asset.Path, coord)
		if domain.IsCode(err, domain.ErrCodeQuarantined) || domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return visit(asset, coord, item)
	})
}

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	var result spi.ReindexResult
	err := hostedVersions(ctx, rt, repo, "packages/", func(asset domain.Asset, coord *spi.Coordinate, item versionInfo) error {
		result.ArtifactsIndexed++
		if err := saveVersionWithTime(ctx, rt, repo, asset, coord, item.Pubspec, item.Published); err != nil {
			return err
		}
		result.MetadataUpdated++
		return nil
	})
	return result, err
}

func proxyIndex(ctx context.Context, rt spi.Runtime, repo domain.Repository, name string) (packageIndex, error) {
	var out packageIndex
	// Pub v2 servers can negotiate the response representation using Accept.
	rel := indexPath(name)
	_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, rel, spi.ProxyCacheOptions{Mutable: true, MaxBytes: spi.PackageMetadataLimit,
		Coordinate: &spi.Coordinate{Name: name}, Headers: http.Header{"Accept": {mediaType}}})
	if err != nil {
		return out, err
	}
	if !found {
		return out, domain.NotFound("upstream Pub package not found")
	}
	data, err := spi.ReadStoredPackageMetadata(ctx, rt, repo, rel)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Name != name {
		return out, domain.UpstreamError("invalid upstream Pub index", err)
	}
	return out, nil
}

func serveIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, name, root string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	out := packageIndex{Name: name}
	seen := map[string]bool{}
	add := func(item versionInfo) {
		if !seen[item.Version] && versionPattern.MatchString(item.Version) {
			item.ArchiveURL = root + "/" + archivePath(name, item.Version)
			out.Versions = append(out.Versions, item)
			seen[item.Version] = true
		}
	}
	for _, member := range members {
		if member.Type == domain.RepoTypeHosted {
			err := hostedVersions(ctx, rt, member, "packages/"+name+"/versions/", func(_ domain.Asset, _ *spi.Coordinate, item versionInfo) error {
				add(item)
				return nil
			})
			if err != nil {
				return err
			}
			continue
		}
		index, err := proxyIndex(ctx, rt, member, name)
		if req.Repository.Type == domain.RepoTypeGroup && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden)) {
			continue
		}
		if err != nil {
			return err
		}
		for _, item := range index.Versions {
			if !versionPattern.MatchString(item.Version) {
				continue
			}
			visible, err := spi.PackageIndexVisible(ctx, rt, member, archivePath(name, item.Version))
			if err != nil {
				return err
			}
			if visible {
				add(item)
			}
		}
	}
	if len(out.Versions) == 0 {
		return domain.NotFound("Pub package not found")
	}
	slices.SortFunc(out.Versions, func(a, b versionInfo) int {
		if result := compareVersion(a.Version, b.Version); result != 0 {
			return result
		}
		return strings.Compare(a.Version, b.Version)
	})
	out.Latest = out.Versions[len(out.Versions)-1]
	for i := len(out.Versions) - 1; i >= 0; i-- {
		core, _, _ := strings.Cut(out.Versions[i].Version, "+")
		if !strings.Contains(core, "-") {
			out.Latest = out.Versions[i]
			break
		}
	}
	return spi.ServePackageJSON(w, r, mediaType, out)
}

func archiveOptions(rt spi.Runtime, coord *spi.Coordinate) spi.ProxyCacheOptions {
	return spi.ProxyCacheOptions{Coordinate: coord, Fetch: func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
		index, err := proxyIndex(ctx, rt, repo, coord.Name)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
		for _, item := range index.Versions {
			if item.Version == coord.Version && item.ArchiveURL != "" {
				base := strings.TrimRight(repo.Upstream.URL, "/") + "/" + indexPath(coord.Name)
				up, err := spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{Reference: spi.ResolveUpstreamReference(base, item.ArchiveURL)})
				if err == nil {
					up.ExpectedSHA256 = item.SHA256
				}
				return up, err
			}
		}
		return rt.FetchUpstream(ctx, repo, rel)
	}}
}

func (*Driver) AssetFacts(asset domain.Asset, art domain.Artifact, read spi.CompanionReader) spi.AssetFacts {
	if !strings.HasSuffix(asset.Path, ".tar.gz") {
		return spi.AssetFacts{}
	}
	var doc struct {
		Version string `json:"version"`
		SHA256  string `json:"archive_sha256"`
		Spec    struct {
			Environment struct {
				SDK string `json:"sdk"`
			} `json:"environment"`
			Dependencies map[string]json.RawMessage `json:"dependencies"`
		} `json:"pubspec"`
	}
	if json.Unmarshal(read(asset.Path+".json"), &doc) != nil || doc.Version != art.Version || doc.SHA256 != asset.SHA256 {
		return spi.AssetFacts{}
	}
	facts := spi.AssetFacts{RequiredSDK: doc.Spec.Environment.SDK}
	for name := range doc.Spec.Dependencies {
		facts.DependencyNames = append(facts.DependencyNames, name)
	}
	slices.Sort(facts.DependencyNames)
	return facts
}
