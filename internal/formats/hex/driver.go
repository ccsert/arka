package hex

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)
var _ spi.RepositoryReindexer = (*Driver)(nil)

const publishPath = "api/publish"
const archiveType = "application/x-tar"

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func New() *Driver { return &Driver{} }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "hex", DisplayName: "Elixir / Erlang Hex", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func packagePath(c *spi.Coordinate) string { return "api/packages/" + c.Name }
func releasePath(c *spi.Coordinate) string { return packagePath(c) + "/releases/" + c.Version }
func archivePath(c *spi.Coordinate) string { return "tarballs/" + c.Name + "-" + c.Version + ".tar" }

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	p, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	switch rel {
	case publishPath, "names", "versions", "public_key":
		return rel, nil, nil
	}
	if len(p) == 2 && p[0] == "packages" && namePattern.MatchString(p[1]) {
		return rel, &spi.Coordinate{Name: p[1]}, nil
	}
	if len(p) == 2 && p[0] == "tarballs" {
		file := strings.TrimSuffix(p[1], ".json")
		if base, ok := strings.CutSuffix(file, ".tar"); ok {
			name, version, _ := strings.Cut(base, "-")
			if namePattern.MatchString(name) && spi.ValidPackageSemver(version) {
				return rel, &spi.Coordinate{Name: name, Version: version}, nil
			}
		}
	}
	if len(p) >= 3 && p[0] == "api" && p[1] == "packages" && namePattern.MatchString(p[2]) {
		c := &spi.Coordinate{Name: p[2]}
		switch {
		case len(p) == 3:
			return rel, c, nil
		case len(p) == 4 && p[3] == "releases":
			return rel, c, nil
		case len(p) == 5 && p[3] == "releases" && spi.ValidPackageSemver(p[4]):
			c.Version = p[4]
			return rel, c, nil
		}
	}
	return "", nil, domain.InvalidInput("invalid Hex repository path")
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	if _, err := spi.PackagePathParts(rel); err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if strings.HasPrefix(rel, "api/") || strings.HasPrefix(rel, "packages/") || rel == "names" || rel == "versions" || rel == "public_key" {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	p, c, err := d.ParsePath(rel)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if p != archivePath(c) {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: p, DerivedPaths: []string{p + ".json"}}, nil
}
func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	p, c, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if c == nil || p != archivePath(c) {
		return domain.Asset{}, domain.InvalidInput("Hex migration requires a tarball")
	}
	asset, _, err := storeArchive(ctx, rt, repo, c, body, sha, nil)
	return asset, err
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
	root := spi.RepositoryURL(req.BaseURL, req.Repository)
	put := r.Method == http.MethodPut && c != nil && rel == archivePath(c)
	post := r.Method == http.MethodPost && (rel == publishPath || (c != nil && rel == packagePath(c)+"/releases"))
	if (put || post) && req.Repository.Type == domain.RepoTypeHosted {
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		var principal *domain.Principal
		if post {
			principal = &req.Principal
		}
		asset, c, err := storeArchive(ctx, rt, req.Repository, c, r.Body, "", principal)
		if err != nil {
			return err
		}
		w.Header().Set("Location", root+"/"+releasePath(c))
		if post {
			writePublishResponse(w, r, makeRelease(root, c, asset))
		} else {
			w.WriteHeader(http.StatusCreated)
		}
		return nil
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	if c == nil || strings.HasPrefix(rel, "packages/") {
		ctx = spi.ProtocolDiscoveryContext(ctx, rt)
		r = r.WithContext(ctx)
	}
	if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
		return err
	}
	switch {
	case rel == "names" || rel == "versions" || rel == "public_key" || strings.HasPrefix(rel, "packages/"):
		return d.serveRegistry(w, r, req, rt, rel, c)
	case c == nil:
		return domain.NotFound("Hex resource not found")
	case rel == archivePath(c):
		return spi.ServePackageDownload(w, r, rt, req, rel, spi.ProxyCacheOptions{Coordinate: c, ContentType: archiveType})
	case rel == packagePath(c):
		return d.servePackage(w, r, req, rt, c, root)
	case rel == releasePath(c):
		return serveRelease(w, r, req, rt, c, root)
	default:
		return domain.NotFound("Hex resource not found")
	}
}

func writePublishResponse(w http.ResponseWriter, r *http.Request, release release) {
	const erlang = "application/vnd.hex+erlang"
	if r.Header.Get("Accept") != erlang {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(release)
		return
	}
	fields := [][2]string{{"version", release.Version}, {"url", release.URL}, {"checksum", release.Checksum}, {"inserted_at", release.InsertedAt}}
	// The Hex API client reads a map of Erlang binary strings in external term format.
	body := binary.BigEndian.AppendUint32([]byte{131, 116}, uint32(len(fields)))
	for _, field := range fields {
		for _, value := range field {
			body = binary.BigEndian.AppendUint32(append(body, 109), uint32(len(value)))
			body = append(body, value...)
		}
	}
	w.Header().Set("Content-Type", erlang)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(body)
}

func (d *Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	return spi.ReindexPackageCompanions(ctx, rt, repo, "tarballs/", func(p string) string {
		if _, c, err := d.ParsePath(p); err == nil && c != nil && p == archivePath(c) {
			return p + ".json"
		}
		return ""
	}, d)
}
func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Configure Hex repository", Language: "bash", Content: configureHexRepository(base, repo)},
		{Title: "Declare a dependency in mix.exs", Language: "elixir", Content: `{:demo, "~> 1.0", repo: "` + repo.Name + `"}`},
		{Title: "Upload a tarball", Language: "bash", Content: "curl --upload-file demo-1.0.0.tar '" + root + "/tarballs/demo-1.0.0.tar'"},
	}
}

func configureHexRepository(base string, repo domain.Repository) string {
	return "mix hex.repo add " + spi.ShellQuote(repo.Name) + " " + spi.ShellQuote(spi.RepositoryURL(base, repo)) + " --public-key /path/to/trusted-public-key.pem"
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".tar")}
}
