package cran

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)
var _ spi.RepositoryReindexer = (*Driver)(nil)

var packageName = regexp.MustCompile(`^[A-Za-z](?:[A-Za-z0-9.]*[A-Za-z0-9])?$`)
var packageVersion = regexp.MustCompile(`^[0-9]+(?:[.-][0-9]+)+$`)
var rVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "cran", DisplayName: "R / CRAN", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func indexFile(name string) bool {
	return name == "PACKAGES" || name == "PACKAGES.gz" || name == "PACKAGES.rds"
}
func extension(name string) string {
	for _, ext := range []string{".tar.gz", ".tgz", ".zip"} {
		if strings.HasSuffix(name, ext) {
			return ext
		}
	}
	return ""
}
func mediaType(name string) string {
	if extension(name) == ".zip" {
		return "application/zip"
	}
	return "application/gzip"
}
func validContrib(parts []string) bool {
	if slices.Equal(parts, []string{"src", "contrib"}) {
		return true
	}
	n := len(parts)
	return n >= 4 && parts[0] == "bin" && parts[n-2] == "contrib" && rVersion.MatchString(parts[n-1])
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	invalid := domain.InvalidInput("invalid CRAN repository path")
	if !strings.Contains(rel, "/") && strings.HasSuffix(rel, ".tar.gz") {
		rel = "src/contrib/" + rel
	}
	p, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	if !validContrib(p[:len(p)-1]) {
		return "", nil, invalid
	}
	name := p[len(p)-1]
	if indexFile(name) {
		return rel, nil, nil
	}
	filename := strings.TrimSuffix(name, ".description.json")
	ext := extension(filename)
	pkg, version, ok := strings.Cut(strings.TrimSuffix(filename, ext), "_")
	if ext == "" || !ok || !packageName.MatchString(pkg) || !packageVersion.MatchString(version) || (p[0] == "src") != (ext == ".tar.gz") {
		return "", nil, invalid
	}
	return rel, &spi.Coordinate{Name: pkg, Version: version}, nil
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	if indexFile(rel) {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, c, err := d.ParsePath(rel)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if c == nil || extension(clean) == "" {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: clean, DerivedPaths: []string{clean + ".description.json"}}, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, c, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if c == nil || extension(clean) == "" {
		return domain.Asset{}, domain.InvalidInput("CRAN migration requires a package archive")
	}
	return storeArchive(ctx, rt, repo, clean, c, body, sha)
}

func storeArchive(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel string, c *spi.Coordinate, body io.Reader, sha string) (domain.Asset, error) {
	f, size, cleanup, err := spi.SpoolPackage(body, spi.PackageArchiveLimit)
	if err != nil {
		return domain.Asset{}, err
	}
	defer cleanup()
	match := func(entry string) bool { return entry == c.Name+"/DESCRIPTION" }
	var desc []byte
	if extension(rel) == ".zip" {
		desc, err = spi.ZipPackageFile(f, size, match)
	} else {
		desc, err = spi.GzipPackageFile(f, match)
	}
	if err != nil {
		return domain.Asset{}, err
	}
	items, err := parseDCF(desc)
	if err != nil || len(items) != 1 || items[0]["Package"] != c.Name || items[0]["Version"] != c.Version {
		return domain.Asset{}, domain.InvalidInput("CRAN DESCRIPTION identity must match the archive path")
	}
	data, err := json.Marshal(items[0])
	if err != nil {
		return domain.Asset{}, err
	}
	return spi.StorePackageArchive(ctx, rt, repo, rel, mediaType(rel), sha, f, c, spi.PackageCompanion{Path: rel + ".description.json", ContentType: "application/json", Data: data})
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
	if r.Method == http.MethodPut && extension(rel) != "" && c != nil && req.Repository.Type == domain.RepoTypeHosted {
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		if _, err := storeArchive(ctx, rt, req.Repository, rel, c, r.Body, ""); err != nil {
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
	case c == nil && path.Base(rel) != "PACKAGES.rds":
		return d.serveIndex(w, r, req, rt, rel)
	case c != nil && extension(rel) != "":
		return spi.ServePackageDownload(w, r, rt, req, rel, spi.ProxyCacheOptions{Coordinate: c, ContentType: mediaType(rel)})
	default:
		return domain.NotFound("CRAN asset not found")
	}
}

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	return spi.ReindexPackageCompanions(ctx, rt, repo, "", func(p string) string {
		if _, c, err := d.ParsePath(p); err == nil && c != nil && extension(p) != "" {
			return p + ".description.json"
		}
		return ""
	}, d)
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Configure repository", Language: "r", Content: "options(repos = c(Arka = '" + root + "'))"},
		{Title: "Install a package", Language: "r", Content: "install.packages('demo')"},
		{Title: "Upload a source package", Language: "bash", Content: "curl --upload-file demo_1.0.0.tar.gz '" + root + "/src/contrib/demo_1.0.0.tar.gz'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".tar.gz", ".tgz", ".zip"), Compare: func(a, b string) int { return spi.CompareSegments(a, b, nil) }}
}
