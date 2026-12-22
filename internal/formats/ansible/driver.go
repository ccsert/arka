package ansible

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)

const (
	collections = "api/v3/collections/"
	publishPath = "api/v3/artifacts/collections"
	imports     = "api/v3/imports/collections/"
	archiveType = "application/gzip"
)

var componentPattern = regexp.MustCompile(`^[a-z0-9_]+$`)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "ansible", DisplayName: "Ansible Galaxy", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func valid(c *spi.Coordinate) bool {
	return componentPattern.MatchString(c.Namespace) && componentPattern.MatchString(c.Name) && spi.ValidPackageSemver(c.Version)
}
func identity(c *spi.Coordinate) string       { return c.Namespace + "-" + c.Name + "-" + c.Version }
func artifactPath(c *spi.Coordinate) string   { return "artifacts/" + identity(c) + ".tar.gz" }
func collectionPath(c *spi.Coordinate) string { return collections + c.Namespace + "/" + c.Name + "/" }
func versionPath(c *spi.Coordinate) string    { return collectionPath(c) + "versions/" + c.Version + "/" }
func parseIdentity(raw string) *spi.Coordinate {
	p := strings.SplitN(raw, "-", 3)
	if len(p) != 3 {
		return nil
	}
	c := &spi.Coordinate{Namespace: p[0], Name: p[1], Version: p[2]}
	if !valid(c) {
		return nil
	}
	return c
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	rawPath, query, hasQuery := strings.Cut(rel, "?")
	rel = strings.TrimSuffix(rawPath, "/")
	if hasQuery {
		if !strings.HasSuffix(rel, "/versions") {
			return "", nil, domain.InvalidInput("invalid Galaxy cache path")
		}
		if _, err := paginationQuery(query); err != nil {
			return "", nil, domain.InvalidInput("invalid Galaxy cache query")
		}
	}
	p, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	switch rel {
	case "api", "api/v3", publishPath:
		return rel, nil, nil
	}
	if len(p) == 2 && p[0] == "artifacts" {
		file := strings.TrimSuffix(p[1], ".json")
		if base, ok := strings.CutSuffix(file, ".tar.gz"); ok {
			if c := parseIdentity(base); c != nil {
				return rel, c, nil
			}
		}
	}
	if len(p) == 5 && strings.HasPrefix(rel, imports) {
		if c := parseIdentity(p[4]); c != nil {
			return rel, c, nil
		}
	}
	if len(p) >= 5 && len(p) <= 7 && strings.HasPrefix(rel, collections) && componentPattern.MatchString(p[3]) && componentPattern.MatchString(p[4]) {
		c := &spi.Coordinate{Namespace: p[3], Name: p[4]}
		switch {
		case len(p) == 5, len(p) == 6 && p[5] == "versions":
			return rel, c, nil
		case len(p) == 7 && p[5] == "versions" && spi.ValidPackageSemver(p[6]):
			c.Version = p[6]
			return rel, c, nil
		}
	}
	return "", nil, domain.InvalidInput("invalid Ansible Galaxy path")
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	if _, err := spi.PackagePathParts(strings.TrimSuffix(rel, "/")); err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if rel == "api" || strings.HasPrefix(rel, "api/") {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, c, err := d.ParsePath(rel)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if clean != artifactPath(c) {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: clean, DerivedPaths: []string{clean + ".json"}}, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	p, c, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if c == nil || p != artifactPath(c) {
		return domain.Asset{}, domain.InvalidInput("Ansible migration requires a collection tarball")
	}
	asset, _, err := storeArchive(ctx, rt, repo, c, body, sha, nil)
	return asset, err
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	if strings.Contains(req.RelPath, "?") {
		spi.ProtocolError(w, domain.InvalidInput("invalid Galaxy request path"))
		return
	}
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
	put := r.Method == http.MethodPut && c != nil && rel == artifactPath(c)
	post := r.Method == http.MethodPost && rel == publishPath
	if (put || post) && req.Repository.Type == domain.RepoTypeHosted {
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		if post {
			// Include the transfer encoding expansion and standard 76-column MIME wrapping.
			encodedLimit := base64.StdEncoding.EncodedLen(spi.PackageArchiveLimit)
			r.Body = http.MaxBytesReader(w, r.Body, int64(encodedLimit+encodedLimit/76*2+(1<<20)))
			file, header, err := r.FormFile("file")
			if r.MultipartForm != nil {
				defer r.MultipartForm.RemoveAll()
			}
			if err != nil {
				return domain.InvalidInput("Galaxy multipart upload requires file")
			}
			defer file.Close()
			var body io.Reader = file
			if strings.EqualFold(strings.TrimSpace(header.Header.Get("Content-Transfer-Encoding")), "base64") {
				body = base64.NewDecoder(base64.StdEncoding, mimeBase64Reader{file})
			}
			_, c, err := storeArchive(ctx, rt, req.Repository, nil, body, r.FormValue("sha256"), &req.Principal)
			if err != nil {
				return err
			}
			task := root + "/" + imports + identity(c) + "/"
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Location", task)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(struct {
				Task string `json:"task"`
			}{task})
			return nil
		}
		if _, _, err := storeArchive(ctx, rt, req.Repository, c, r.Body, "", nil); err != nil {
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
	case rel == "api":
		return spi.ServePackageJSON(w, r, "application/json", map[string]any{"available_versions": map[string]string{"v3": "v3/"}})
	case rel == "api/v3":
		return spi.ServePackageJSON(w, r, "application/json", map[string]string{"collections": "collections/"})
	case c == nil:
		return domain.NotFound("Galaxy resource not found")
	case rel == artifactPath(c):
		return spi.ServePackageDownload(w, r, rt, req, rel, downloadOptions(rt, c))
	case strings.HasPrefix(rel, imports):
		asset, err := spi.CheckDownloadAllowed(ctx, rt, req.Repository, artifactPath(c))
		if err != nil {
			return err
		}
		return spi.ServePackageJSON(w, r, "application/json", map[string]string{"state": "completed", "finished_at": asset.CreatedAt.UTC().Format(time.RFC3339Nano)})
	case strings.HasPrefix(rel, collections) && c.Version != "":
		return serveVersion(w, r, req, rt, c, root)
	case strings.HasPrefix(rel, collections):
		return d.serveCollection(w, r, req, rt, c, root, strings.HasSuffix(rel, "/versions"))
	default:
		return domain.NotFound("Galaxy resource not found")
	}
}

// The base64 decoder ignores CRLF. MIME transport also permits horizontal whitespace.
type mimeBase64Reader struct{ io.Reader }

func (r mimeBase64Reader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		n, err := r.Reader.Read(p)
		clean := p[:0]
		for _, b := range p[:n] {
			if b != ' ' && b != '\t' {
				clean = append(clean, b)
			}
		}
		if len(clean) > 0 || err != nil {
			return len(clean), err
		}
	}
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "Configure Galaxy server", Language: "ini", Content: "[galaxy]\nserver_list = arka\n\n[galaxy_server.arka]\nurl = " + root + "/api/\n"},
		{Title: "Install a collection", Language: "bash", Content: "ansible-galaxy collection install example.demo --server arka"},
		{Title: "Publish a collection", Language: "bash", Content: "ansible-galaxy collection publish example-demo-1.0.0.tar.gz --server arka"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".tar.gz")}
}
