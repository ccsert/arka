package alpine

import (
	"context"
	"encoding/json"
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

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "alpine", DisplayName: "Alpine Linux APK", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(json.RawMessage) error { return nil }

const defaultPrefix = "v3.20/main"
const indexName = "APKINDEX.tar.gz"

var apkName = regexp.MustCompile(`^(.+)-([0-9][^-]*(?:-r[0-9]+)?)\.apk$`)

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	parts, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	file := parts[len(parts)-1]
	if file == indexName || file == indexName+".sig" {
		if len(parts) == 2 || len(parts) == 4 {
			return rel, nil, nil
		}
	} else if strings.HasSuffix(file, ".apk") && (len(parts) == 1 || len(parts) == 2 || len(parts) == 4) {
		if match := apkName.FindStringSubmatch(file); match != nil {
			return rel, &spi.Coordinate{Name: match[1], Version: match[2]}, nil
		}
		return rel, nil, nil
	}
	return "", nil, domain.InvalidInput("invalid Alpine package or index path")
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	if file := path.Base(rel); file == indexName || file == indexName+".sig" {
		if _, err := spi.PackagePathParts(rel); err != nil {
			return spi.MigrationAssetPlan{}, err
		}
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, coord, err := d.ParsePath(rel)
	if strings.Count(clean, "/") == 1 {
		clean = defaultPrefix + "/" + clean
	}
	if coord == nil || !strings.Contains(clean, "/") {
		// Bare migrations need .PKGINFO to determine architecture.
		clean = ""
	}
	return spi.MigrationAssetPlan{TargetPath: clean}, err
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, _, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if !strings.HasSuffix(clean, ".apk") {
		return domain.Asset{}, domain.InvalidInput("upload requires an APK package")
	}
	file, size, cleanup, err := spi.SpoolPackage(body, 2<<30)
	if err != nil {
		return domain.Asset{}, err
	}
	defer cleanup()
	pkg, err := parseAPK(file, size)
	if err != nil {
		return domain.Asset{}, err
	}
	parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
	prefix := defaultPrefix
	if len(parts) == 4 {
		prefix = strings.Join(parts[:2], "/")
	}
	if len(parts) > 1 && parts[len(parts)-2] != pkg.Arch {
		return domain.Asset{}, domain.InvalidInput("APK architecture differs from its path")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, err
	}
	canonical := prefix + "/" + pkg.Arch + "/" + pkg.filename()
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: canonical, Body: file,
		ContentType: "application/vnd.alpine.apk", Coordinate: &spi.Coordinate{Name: pkg.Name, Version: pkg.Version}, ExpectedSHA256: sha})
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
		asset, err := d.ImportAsset(ctx, rt, req.Repository, rel, "", r.Body, "")
		if err == nil {
			w.Header().Set("Location", spi.RepositoryURL(req.BaseURL, req.Repository)+"/"+asset.Path)
			w.WriteHeader(http.StatusCreated)
		}
		return err
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
		if coord == nil && path.Base(rel) == indexName {
			return serveIndex(w, r, req, rt, rel)
		}
		return serveDownload(w, r, req, rt, rel, coord)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "/etc/apk/repositories", Language: "text", Content: root + "/" + defaultPrefix},
		{Title: "Install a package", Language: "bash", Content: "apk add --repository '" + root + "/" + defaultPrefix + "' --allow-untrusted <package>"},
		{Title: "Upload an APK", Language: "bash", Content: "curl --upload-file demo-1.0-r0.apk '" + root + "/demo-1.0-r0.apk'"},
	}
}

func serveDownload(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string, coord *spi.Coordinate) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	mutable := !strings.HasSuffix(rel, ".apk")
	for _, member := range members {
		target := rel
		if member.Type == domain.RepoTypeHosted && strings.Count(rel, "/") == 1 {
			target = defaultPrefix + "/" + rel
		}
		_, err := spi.ResolvePackageDownload(ctx, rt, member, target, spi.ProxyCacheOptions{Coordinate: coord, Mutable: mutable})
		if domain.IsCode(err, domain.ErrCodeNotFound) || (req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden)) {
			continue
		}
		if err != nil {
			return err
		}
		return spi.ServeAsset(w, r, rt, member, target, spi.ServeAssetOptions{AllowPresignRedirect: !mutable})
	}
	return domain.NotFound("Alpine package or index not found")
}
