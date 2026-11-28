package swift

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)

var scopePattern = regexp.MustCompile(`(?i)^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var namePattern = regexp.MustCompile(`(?i)^[a-z0-9]+(?:[-_][a-z0-9]+)*$`)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "swift", DisplayName: "Swift Package Registry", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

const (
	archiveType  = "application/zip"
	jsonType     = "application/json"
	manifestType = "text/x-swift"
)

func packagePath(c *spi.Coordinate) string { return c.Namespace + "/" + c.Name }
func releasePath(c *spi.Coordinate) string { return packagePath(c) + "/" + c.Version }
func releaseDir(c *spi.Coordinate) string  { return "packages/" + releasePath(c) + "/" }
func archivePath(c *spi.Coordinate) string {
	return releaseDir(c) + c.Namespace + "." + c.Name + "-" + c.Version + ".zip"
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	invalid := domain.InvalidInput("invalid Swift registry path")
	if rel == "identifiers" || rel == "login" {
		return rel, nil, nil
	}
	p, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	stored := len(p) == 5 && p[0] == "packages"
	if stored {
		p = p[1:]
	}
	if len(p) < 2 || len(p) > 4 || len(p[0]) > 39 || len(p[1]) > 100 || !scopePattern.MatchString(p[0]) || !namePattern.MatchString(p[1]) {
		return "", nil, invalid
	}
	c := &spi.Coordinate{Namespace: strings.ToLower(p[0]), Name: strings.ToLower(p[1])}
	if len(p) == 2 {
		return packagePath(c), c, nil
	}
	var isZip bool
	c.Version = p[2]
	if len(p) == 3 {
		c.Version, isZip = strings.CutSuffix(c.Version, ".zip")
	}
	if !spi.ValidPackageSemver(c.Version) {
		return "", nil, invalid
	}
	if stored {
		switch p[3] {
		case "Package.swift", "metadata.json":
			return releaseDir(c) + p[3], c, nil
		default:
			if strings.EqualFold(p[3], strings.TrimPrefix(archivePath(c), releaseDir(c))) {
				return archivePath(c), c, nil
			}
		}
		return "", nil, invalid
	}
	if len(p) == 4 {
		if p[3] != "Package.swift" {
			return "", nil, invalid
		}
		return releasePath(c) + "/Package.swift", c, nil
	}
	if isZip {
		return releasePath(c) + ".zip", c, nil
	}
	return releasePath(c), c, nil
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	clean, c, err := d.ParsePath(rel)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if !strings.HasSuffix(clean, ".zip") {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: archivePath(c), DerivedPaths: []string{releaseDir(c) + "Package.swift", releaseDir(c) + "metadata.json"}}, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, c, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if !strings.HasSuffix(clean, ".zip") {
		return domain.Asset{}, domain.InvalidInput("Swift migration requires a ZIP archive")
	}
	return storeRelease(ctx, rt, repo, c, body, nil, sha)
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	w.Header().Set("Content-Version", "1")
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
	if r.Method == http.MethodPut && req.Repository.Type == domain.RepoTypeHosted && c != nil && c.Version != "" && rel == releasePath(c) {
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		return publish(w, r, req, rt, c, root)
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !(rel == "login" && r.Method == http.MethodPost) {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	if c == nil {
		ctx = spi.ProtocolDiscoveryContext(ctx, rt)
	}
	if rel == "login" && !req.Principal.Authenticated {
		w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
	}
	if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
		return err
	}
	switch {
	case rel == "login":
		if !req.Principal.Authenticated {
			return domain.Unauthorized("Swift registry credentials required")
		}
		w.WriteHeader(http.StatusOK)
		return nil
	case rel == "identifiers":
		return serveIdentifiers(w, r.WithContext(ctx), req, rt)
	case c.Version == "":
		return serveReleases(w, r, req, rt, c, root)
	case strings.HasSuffix(rel, ".zip") && rel != releasePath(c):
		return serveArchive(w, r, req, rt, c)
	case strings.HasSuffix(rel, "/Package.swift"):
		return serveRelease(w, r, req, rt, c, true)
	case rel == releasePath(c):
		return serveRelease(w, r, req, rt, c, false)
	default:
		return domain.NotFound("Swift resource not found")
	}
}

func archiveOptions(c *spi.Coordinate) spi.ProxyCacheOptions {
	return spi.ProxyCacheOptions{Coordinate: c, ContentType: archiveType, UpstreamPaths: []string{releasePath(c) + ".zip"}}
}

func serveArchive(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate) error {
	members, err := spi.PackageMembers(r.Context(), rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		_, err := spi.ResolvePackageDownload(r.Context(), rt, member, archivePath(c), archiveOptions(c))
		if spi.PackageMemberMiss(err, req) {
			continue
		}
		if err != nil {
			return err
		}
		return spi.ServeAsset(w, r, rt, member, archivePath(c), spi.ServeAssetOptions{AllowPresignRedirect: true, ContentTypeOverride: archiveType,
			AssetHeaders: func(h http.Header, a domain.Asset) {
				h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": c.Namespace + "." + c.Name + "-" + c.Version + ".zip"}))
				if digest, err := hex.DecodeString(a.SHA256); err == nil && len(digest) == 32 {
					h.Set("Digest", "sha-256="+base64.StdEncoding.EncodeToString(digest))
				}
			}})
	}
	return domain.NotFound("Swift archive not found")
}

func publish(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, c *spi.Coordinate, root string) error {
	var body io.Reader = r.Body
	var metadata json.RawMessage
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, spi.PackageArchiveLimit+spi.PackageMetadataLimit+(1<<20))
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			return domain.InvalidInput("invalid Swift multipart upload")
		}
		defer r.MultipartForm.RemoveAll()
		parts := r.MultipartForm.File["source-archive"]
		if len(parts) != 1 {
			return domain.InvalidInput("exactly one source-archive is required")
		}
		file, err := parts[0].Open()
		if err != nil {
			return err
		}
		defer file.Close()
		body = file
		metadata = json.RawMessage(r.FormValue("metadata"))
		if parts := r.MultipartForm.File["metadata"]; len(parts) == 1 {
			meta, err := parts[0].Open()
			if err != nil {
				return err
			}
			defer meta.Close()
			metadata, err = spi.ReadArchiveMetadata(meta)
			if err != nil {
				return err
			}
		}
	}
	if _, err := storeRelease(r.Context(), rt, req.Repository, c, body, metadata, ""); err != nil {
		return err
	}
	w.Header().Set("Location", root+"/"+releasePath(c))
	w.WriteHeader(http.StatusCreated)
	return nil
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Configure Swift registry", Language: "bash", Content: "swift package-registry set --scope example '" + root + "'"},
		{Title: "Authenticate", Language: "bash", Content: "swift package-registry login '" + root + "'"},
		{Title: "Publish", Language: "bash", Content: "swift package-registry publish example.demo 1.0.0 --url '" + root + "'"},
	}
}
