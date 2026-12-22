package pub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)
var _ spi.RepositoryReindexer = (*Driver)(nil)

const (
	mediaType  = "application/vnd.pub.v2+json"
	newUpload  = "api/packages/versions/newUpload"
	finalize   = "api/packages/versions/finalize"
	newVersion = "api/packages/versions/new"
	maxArchive = 256 << 20
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?(?:\+[a-zA-Z0-9-]+(?:\.[a-zA-Z0-9-]+)*)?$`)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "pub", DisplayName: "Dart / Flutter Pub", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func archivePath(name, version string) string {
	return "packages/" + name + "/versions/" + version + ".tar.gz"
}
func indexPath(name string) string { return "api/packages/" + name }

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	parts, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	if rel == newUpload || rel == newVersion || rel == finalize {
		return rel, nil, nil
	}
	if len(parts) == 3 && parts[0] == "api" && parts[1] == "packages" && namePattern.MatchString(parts[2]) {
		return rel, &spi.Coordinate{Name: parts[2]}, nil
	}
	if len(parts) == 4 && parts[0] == "packages" && namePattern.MatchString(parts[1]) && parts[2] == "versions" {
		if v, ok := strings.CutSuffix(parts[3], ".tar.gz"); ok && versionPattern.MatchString(v) {
			return rel, &spi.Coordinate{Name: parts[1], Version: v}, nil
		}
		if v, ok := strings.CutSuffix(parts[3], ".tar.gz.json"); ok && versionPattern.MatchString(v) {
			return rel, &spi.Coordinate{Name: parts[1], Version: v}, nil
		}
	}
	if len(parts) == 3 && parts[0] == "api" && parts[1] == "archives" {
		if name, remainder, ok := strings.Cut(parts[2], "-"); ok && namePattern.MatchString(name) {
			version, gz := strings.CutSuffix(remainder, ".tar.gz")
			if gz && versionPattern.MatchString(version) {
				return archivePath(name, version), &spi.Coordinate{Name: name, Version: version}, nil
			}
		}
	}
	return "", nil, domain.InvalidInput("invalid Pub repository path")
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	if _, err := spi.PackagePathParts(rel); err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if strings.HasPrefix(rel, "api/packages/") || strings.HasSuffix(rel, ".tar.gz.json") {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, coord, err := d.ParsePath(rel)
	if err == nil && (coord == nil || coord.Version == "") {
		err = domain.InvalidInput("migration requires a Pub archive")
	}
	return spi.MigrationAssetPlan{TargetPath: clean, DerivedPaths: []string{clean + ".json"}}, err
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, coord, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if coord == nil || coord.Version == "" || !strings.HasSuffix(clean, ".tar.gz") {
		return domain.Asset{}, domain.InvalidInput("upload requires a Pub package archive")
	}
	return storeArchive(ctx, rt, repo, coord, body, sha, false)
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	rel, coord, err := d.ParsePath(req.RelPath)
	if err == nil {
		err = d.serve(w, r, req, rt, rel, coord)
	}
	if err != nil {
		w.Header().Set("Content-Type", mediaType)
		status, message := http.StatusInternalServerError, "repository operation failed"
		if de, ok := domain.AsError(err); ok {
			if de.LicensePolicy != nil && spi.WritePolicyProblem(w, err) {
				return
			}
			status, message = de.Status, de.Message
			if de.Code == domain.ErrCodeQuarantined {
				w.Header().Set("X-Arka-Error-Code", string(de.Code))
			}
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"message": message}})
	}
}

func (d *Driver) serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string, coord *spi.Coordinate) error {
	ctx := r.Context()
	root := spi.RepositoryURL(req.BaseURL, req.Repository)
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	publishing := (get && (rel == newVersion || rel == finalize)) || (r.Method == http.MethodPost && rel == newUpload) || (r.Method == http.MethodPut && strings.HasSuffix(rel, ".tar.gz"))
	if publishing {
		if req.Repository.Type != domain.RepoTypeHosted {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return nil
		}
		authCtx := ctx
		if rel == newVersion || rel == newUpload || rel == finalize {
			authCtx = spi.ProtocolDiscoveryContext(ctx, rt)
		}
		if err := rt.Authorize(authCtx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		switch rel {
		case newVersion:
			return spi.ServePackageJSON(w, r, mediaType, map[string]any{"url": root + "/" + newUpload, "fields": map[string]string{}})
		case finalize:
			name, version := r.URL.Query().Get("package"), r.URL.Query().Get("version")
			if !namePattern.MatchString(name) || !versionPattern.MatchString(version) {
				return domain.InvalidInput("invalid package publication")
			}
			target := archivePath(name, version)
			ctx = spi.ProtocolAssetContext(ctx, rt, req.Repository, target)
			if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
				return err
			}
			if _, err := spi.CheckDownloadAllowed(ctx, rt, req.Repository, target); err != nil {
				return err
			}
			return spi.ServePackageJSON(w, r, mediaType, map[string]any{"success": map[string]string{"message": "Successfully uploaded package."}})
		case newUpload:
			return publishMultipart(w, r, req, rt, root)
		default:
			if _, err := storeArchive(ctx, rt, req.Repository, coord, r.Body, "", true); err != nil {
				return err
			}
			w.WriteHeader(http.StatusCreated)
			return nil
		}
	}
	if get && coord != nil && !strings.HasSuffix(rel, ".tar.gz.json") {
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
		if coord.Version == "" {
			return serveIndex(w, r, req, rt, coord.Name, root)
		}
		return spi.ServePackageDownload(w, r, rt, req, rel, archiveOptions(rt, coord))
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
	return nil
}

func publishMultipart(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, root string) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxArchive+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		return domain.InvalidInput("invalid Pub multipart upload")
	}
	for {
		part, err := reader.NextPart()
		if err != nil {
			return domain.InvalidInput("Pub upload is missing the file part")
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		defer part.Close()
		asset, err := storeArchive(r.Context(), rt, req.Repository, nil, part, "", true)
		if err != nil {
			return err
		}
		p := strings.Split(asset.Path, "/")
		query := url.Values{"package": {p[1]}, "version": {strings.TrimSuffix(p[3], ".tar.gz")}}
		w.Header().Set("Location", root+"/"+finalize+"?"+query.Encode())
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Resolve packages", Language: "bash", Content: "export PUB_HOSTED_URL='" + root + "'\ndart pub get"},
		{Title: "Configure publishing", Language: "yaml", Content: "publish_to: " + root},
		{Title: "Authenticate and publish", Language: "bash", Content: "dart pub token add '" + root + "'\ndart pub publish"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".tar.gz"), Compare: compareVersion}
}
