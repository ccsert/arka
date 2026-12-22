package conda

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)
var _ spi.RepositoryReindexer = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "conda", DisplayName: "Conda / Mamba / Pixi", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(json.RawMessage) error { return nil }

func archiveSuffix(file string) string {
	for _, suffix := range []string{".tar.bz2", ".conda"} {
		if strings.HasSuffix(file, suffix) {
			return suffix
		}
	}
	return ""
}

func channelParts(rel string) ([]string, error) {
	if !strings.Contains(rel, "!") {
		return spi.PackagePathParts(rel)
	}
	// An epoch separator belongs only in the version segment of the archive.
	dir, file, ok := strings.Cut(rel, "/")
	if ok && spi.ValidPackagePart(dir) && archiveSuffix(file) != "" {
		if _, valid := identityFromFilename(dir, file); valid {
			return []string{dir, file}, nil
		}
	}
	return nil, domain.InvalidInput("invalid channel archive")
}

func packageCoordinate(pkg packageInfo) *spi.Coordinate {
	attrs, _ := json.Marshal(struct {
		Build  string `json:"build"`
		Number int64  `json:"buildNumber"`
		Subdir string `json:"subdir"`
	}{pkg.Build, pkg.BuildNumber, pkg.Subdir})
	return &spi.Coordinate{Name: pkg.Name, Version: pkg.Version, VariantAttributes: attrs}
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	parts, err := channelParts(rel)
	if err != nil {
		return "", nil, err
	}
	if rel == "channeldata.json" || (len(parts) == 2 && (parts[1] == "repodata.json" || parts[1] == "current_repodata.json")) {
		return rel, nil, nil
	}
	if len(parts) == 2 && archiveSuffix(parts[1]) != "" {
		if pkg, ok := identityFromFilename(parts[0], parts[1]); ok {
			return rel, packageCoordinate(pkg), nil
		}
	}
	return "", nil, domain.InvalidInput("invalid Conda channel path")
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	if _, err := channelParts(rel); err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	file := path.Base(rel)
	if strings.HasPrefix(file, "repodata.json") || strings.HasPrefix(file, "current_repodata.json") || file == "channeldata.json" {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, _, err := d.ParsePath(rel)
	return spi.MigrationAssetPlan{TargetPath: clean}, err
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, coord, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if coord == nil {
		return domain.Asset{}, domain.InvalidInput("upload requires a Conda package")
	}
	file, size, cleanup, err := spi.SpoolPackage(body, maxPackage)
	if err != nil {
		return domain.Asset{}, err
	}
	defer cleanup()
	pkg, err := readIndex(file, size, clean)
	if err != nil {
		return domain.Asset{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, err
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: clean, Coordinate: packageCoordinate(pkg), Body: file,
		ContentType: "application/octet-stream", ExpectedSHA256: sha})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	rel, coord, err := d.ParsePath(req.RelPath)
	if err == nil {
		err = d.serve(w, r, req, rt, rel, coord)
	}
	if err != nil {
		spi.ProtocolError(w, err)
	}
}

func (d *Driver) serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string, coord *spi.Coordinate) error {
	ctx := r.Context()
	switch r.Method {
	case http.MethodPut, http.MethodPost:
		if req.Repository.Type != domain.RepoTypeHosted {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return nil
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		_, err := d.ImportAsset(ctx, rt, req.Repository, rel, "", r.Body, "")
		if err == nil {
			w.WriteHeader(http.StatusCreated)
		}
		return err
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
		if coord != nil {
			return spi.ServePackageDownload(w, r, rt, req, rel, spi.ProxyCacheOptions{Coordinate: coord})
		}
		return serveMetadata(w, r, req, rt, rel)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: ".condarc", Language: "yaml", Content: "channels:\n  - " + root},
		{Title: "Install a package", Language: "bash", Content: "conda install -c '" + root + "' <package>"},
		{Title: "Upload a package", Language: "bash", Content: "curl --upload-file demo-1.0-0.conda '" + root + "/noarch/demo-1.0-0.conda'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Index, ".conda", ".tar.bz2"), Compare: compareConda, CompareVariant: compareBuild, FileAttributes: true}
}
