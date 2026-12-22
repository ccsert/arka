package cocoapods

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)
var _ spi.RepositoryReindexer = (*Driver)(nil)

const versionIndex = "CocoaPods-version.yml"

var podName = regexp.MustCompile(`^[A-Za-z0-9_+-][A-Za-z0-9_.+-]*$`)
var podVersion = regexp.MustCompile(`^[0-9][A-Za-z0-9_.+-]*$`)
var shardIndex = regexp.MustCompile(`^all_pods_versions_([0-9a-f])_([0-9a-f])_([0-9a-f])\.txt$`)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "cocoapods", DisplayName: "CocoaPods", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func shard(name string) string {
	h := fmt.Sprintf("%x", md5.Sum([]byte(name)))
	return h[0:1] + "/" + h[1:2] + "/" + h[2:3]
}
func specPath(name, version string) string {
	return "Specs/" + shard(name) + "/" + name + "/" + version + "/" + name + ".podspec.json"
}
func archiveMediaType(p string) string {
	switch {
	case strings.HasSuffix(p, ".zip"):
		return "application/zip"
	case strings.HasSuffix(p, ".tar.gz"), strings.HasSuffix(p, ".tgz"):
		return "application/gzip"
	default:
		return ""
	}
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	if rel == versionIndex || shardIndex.MatchString(rel) {
		return rel, nil, nil
	}
	p, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	if len(p) == 7 && p[0] == "Specs" && shard(p[4]) == strings.Join(p[1:4], "/") {
		p = append([]string{"specs"}, p[4:]...)
	}
	if len(p) == 4 && podName.MatchString(p[1]) && podVersion.MatchString(p[2]) {
		c := &spi.Coordinate{Name: p[1], Version: p[2]}
		switch {
		case p[0] == "specs" && p[3] == p[1]+".podspec.json":
			return specPath(p[1], p[2]), c, nil
		case p[0] == "pods" && archiveMediaType(rel) != "":
			return rel, c, nil
		}
	}
	return "", nil, domain.InvalidInput("invalid CocoaPods repository path")
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel, c, err := d.ParsePath(strings.TrimPrefix(remote.Path, "/"))
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if c == nil {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	plan := spi.MigrationAssetPlan{TargetPath: rel}
	if archiveMediaType(rel) != "" {
		plan.DerivedPaths = []string{specPath(c.Name, c.Version)}
	}
	return plan, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, c, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if c == nil {
		return domain.Asset{}, domain.InvalidInput("CocoaPods migration requires a spec or archive")
	}
	return storePod(ctx, rt, repo, clean, c, body, sha)
}

func checkSpec(data []byte, c *spi.Coordinate) error {
	var info struct{ Name, Version string }
	if json.Unmarshal(data, &info) != nil || info.Name != c.Name || info.Version != c.Version {
		return domain.InvalidInput("podspec name and version must match the repository path")
	}
	return nil
}

func storePod(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel string, c *spi.Coordinate, body io.Reader, sha string) (domain.Asset, error) {
	mediaType := archiveMediaType(rel)
	if mediaType == "" {
		data, err := spi.ReadArchiveMetadata(body)
		if err != nil {
			return domain.Asset{}, err
		}
		if err := checkSpec(data, c); err != nil {
			return domain.Asset{}, err
		}
		return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: rel, ContentType: "application/json", Body: bytes.NewReader(data), ExpectedSHA256: sha, Coordinate: c})
	}
	file, size, cleanup, err := spi.SpoolPackage(body, spi.PackageArchiveLimit)
	if err != nil {
		return domain.Asset{}, err
	}
	defer cleanup()
	match := func(entry string) bool {
		dir := path.Dir(entry)
		return path.Base(entry) == c.Name+".podspec.json" && (dir == "." || spi.ValidPackagePart(dir))
	}
	var data []byte
	if mediaType == "application/zip" {
		data, err = spi.ZipPackageFile(file, size, match)
	} else {
		data, err = spi.GzipPackageFile(file, match)
	}
	if err != nil {
		return domain.Asset{}, err
	}
	if data == nil {
		return spi.StorePackageArchive(ctx, rt, repo, rel, mediaType, sha, file, c)
	}
	if err := checkSpec(data, c); err != nil {
		return domain.Asset{}, err
	}
	return spi.StorePackageArchive(ctx, rt, repo, rel, mediaType, sha, file, c, spi.PackageCompanion{Path: specPath(c.Name, c.Version), ContentType: "application/json", Data: data, PreserveExisting: true})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	rel, c, err := d.ParsePath(req.RelPath)
	if err == nil {
		err = d.serve(w, r, req, rt, rel, c)
	}
	if err != nil {
		spi.ProtocolError(w, err)
	}
}

func (d *Driver) serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string, c *spi.Coordinate) error {
	ctx := r.Context()
	if r.Method == http.MethodPut && c != nil && req.Repository.Type == domain.RepoTypeHosted {
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		if _, err := storePod(ctx, rt, req.Repository, rel, c, r.Body, ""); err != nil {
			return err
		}
		w.WriteHeader(http.StatusCreated)
		return nil
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	if c == nil {
		ctx = spi.ProtocolDiscoveryContext(ctx, rt)
		r = r.WithContext(ctx)
	}
	if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
		return err
	}
	switch {
	case rel == versionIndex:
		return serveVersionIndex(w, r, req, rt)
	case c == nil:
		return d.serveShard(w, r, req, rt, rel)
	case archiveMediaType(rel) != "":
		return spi.ServePackageDownload(w, r, rt, req, rel, spi.ProxyCacheOptions{ContentType: archiveMediaType(rel), Coordinate: c})
	default:
		members, err := spi.PackageMembers(ctx, rt, req)
		if err != nil {
			return err
		}
		for _, member := range members {
			_, err := spi.ResolvePackageDownload(ctx, rt, member, rel, spi.ProxyCacheOptions{Mutable: true, ContentType: "application/json", Coordinate: c, MaxBytes: spi.PackageMetadataLimit})
			if spi.PackageMemberMiss(err, req) {
				continue
			}
			if err != nil {
				return err
			}
			if err := checkPodArchives(ctx, rt, member, c); err != nil {
				return err
			}
			return spi.ServeAsset(w, r, rt, member, rel, spi.ServeAssetOptions{ContentTypeOverride: "application/json"})
		}
		return domain.NotFound("podspec not found")
	}
}

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	result, err := spi.ReindexPackageCompanions(ctx, rt, repo, "pods/", func(p string) string {
		if _, c, err := d.ParsePath(p); err == nil && c != nil && archiveMediaType(p) != "" {
			return specPath(c.Name, c.Version)
		}
		return ""
	}, d)
	if err != nil {
		return result, err
	}
	result.ArtifactsIndexed = 0
	err = spi.WalkRepositoryAssets(ctx, rt, repo.ID, "Specs/", func(asset domain.Asset) error {
		if canonical, c, err := d.ParsePath(asset.Path); err == nil && c != nil && canonical == specPath(c.Name, c.Version) {
			result.ArtifactsIndexed++
		}
		return nil
	})
	return result, err
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Podfile source", Language: "ruby", Content: "source '" + root + "/'"},
		{Title: "Install pods", Language: "bash", Content: "pod install"},
		{Title: "Upload a pod", Language: "bash", Content: "curl --upload-file Demo-1.0.0.tar.gz '" + root + "/pods/Demo/1.0.0/Demo-1.0.0.tar.gz'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".zip", ".tar.gz", ".tgz"), Compare: func(a, b string) int { return spi.CompareSegments(a, b, nil) }}
}
