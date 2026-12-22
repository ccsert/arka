package rpm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const rpmType = "application/x-rpm"

type Driver struct {
	cache       spi.MetadataFileCache
	generations spi.RevisionCache[metadataGeneration]
	manifests   spi.RevisionCache[repoMD]
}

var (
	_ spi.FormatDriver      = (*Driver)(nil)
	_ spi.ReindexableFormat = (*Driver)(nil)
)

func (*Driver) AllowsOverwrite(key string) bool {
	_, local, ok := splitMetadataPath(key)
	return ok && (local == repomdPath || isGeneratedPath(local) && !hashedMetadata(local))
}

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "rpm", DisplayName: "RPM (YUM/DNF)",
		Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(raw json.RawMessage) error {
	_, err := readConfig(raw)
	return err
}

func validPath(p string) bool {
	if strings.ContainsAny(p, "\\%?#\x00\r\n\t ") {
		return false
	}
	for segment := range strings.SplitSeq(p, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func coordinate(m packageInfo) *spi.Coordinate {
	if !m.valid() {
		return nil
	}
	attrs, _ := json.Marshal(struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Release     string `json:"release"`
		Arch        string `json:"arch"`
		Epoch       uint64 `json:"epoch"`
		Summary     string `json:"summary"`
		Description string `json:"description"`
		Size        uint64 `json:"size"`
		License     string `json:"license"`
		Group       string `json:"group"`
	}{m.Name, m.Version, m.Release, m.Arch, m.Epoch, m.Summary, m.Description, m.InstalledSize, m.License, m.Group})
	version := m.Version + "-" + m.Release
	if m.Epoch > 0 {
		version = strconv.FormatUint(m.Epoch, 10) + ":" + version
	}
	return &spi.Coordinate{Name: m.Name, Version: version, Namespace: m.Arch, Attributes: attrs}
}

func (*Driver) ParsePath(p string) (string, *spi.Coordinate, error) {
	if !validPath(p) {
		return "", nil, domain.InvalidInput("invalid RPM path")
	}
	return p, coordinate(filenameInfo(p)), nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, p, ct string, body io.Reader, sha string) (domain.Asset, error) {
	if _, _, err := d.ParsePath(p); err != nil {
		return domain.Asset{}, err
	}
	if !strings.HasSuffix(p, ".rpm") {
		return domain.Asset{}, domain.InvalidInput("RPM import requires a .rpm package")
	}

	var consumed bytes.Buffer
	info, err := readRPM(io.TeeReader(body, &consumed), p)
	if err != nil {
		return domain.Asset{}, err
	}
	cfg, err := readConfig(repo.FormatConfig)
	if err != nil {
		return domain.Asset{}, err
	}
	if cfg.RepodataDepth > 0 {
		if _, ok := packagePrefix(p, cfg.RepodataDepth); !ok {
			return domain.Asset{}, domain.InvalidInput("RPM path must include the configured repository directory depth")
		}
	} else if !strings.HasPrefix(p, "packages/") {
		filename := info.Name + "-" + info.Version + "-" + info.Release + "." + info.Arch + ".rpm"
		p = "packages/" + info.Arch + "/" + filename
	}
	if ct == "" {
		ct = rpmType
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: p, ContentType: ct,
		Body: io.MultiReader(&consumed, body), Coordinate: coordinate(info), ExpectedSHA256: sha})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	p, coord, err := d.ParsePath(req.RelPath)
	if err != nil {
		writeError(w, err)
		return
	}
	cfg, err := readConfig(req.Repository.FormatConfig)
	if err != nil {
		writeError(w, err)
		return
	}
	pkg := strings.HasSuffix(p, ".rpm")
	packages := pkg && strings.HasPrefix(p, "packages/")
	ctx := r.Context()
	switch r.Method {
	case http.MethodPut, http.MethodDelete:
		_, nested := packagePrefix(p, cfg.RepodataDepth)
		allowed := packages || r.Method == http.MethodPut && !strings.Contains(p, "/")
		if cfg.RepodataDepth > 0 {
			allowed = nested
		}
		if req.Repository.Type != domain.RepoTypeHosted || !pkg || !allowed {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if r.Method == http.MethodDelete {
			if err := rt.DeleteAsset(ctx, req.Repository, p); err != nil {
				writeError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if _, err := d.ImportAsset(ctx, rt, req.Repository, p, "", r.Body, ""); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		if pkg {
			writeError(w, servePackage(w, r, req, rt, coord))
			return
		}
		err := d.serveMetadata(w, r, req, rt, cfg.RepodataDepth)
		if domain.IsCode(err, domain.ErrCodeConflict) {
			err = d.serveMetadata(w, r, req, rt, cfg.RepodataDepth)
		}
		writeError(w, err)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func repositories(ctx context.Context, req spi.ProtocolRequest, rt spi.Runtime) ([]domain.Repository, error) {
	if req.Repository.Type == domain.RepoTypeGroup {
		return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
	}
	return []domain.Repository{req.Repository}, nil
}

func servePackage(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, coord *spi.Coordinate) error {
	ctx, p := r.Context(), req.RelPath
	members, err := repositories(ctx, req, rt)
	if err != nil {
		return err
	}
	for _, repo := range members {
		stored := p
		switch repo.Type {
		case domain.RepoTypeProxy:
			_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, p, spi.ProxyCacheOptions{Coordinate: coord,
				ContentType: rpmType, UpstreamPaths: []string{(&url.URL{Path: p}).EscapedPath()}})
			if err != nil {
				return err
			}
			if !found {
				continue
			}
		case domain.RepoTypeHosted:
			if !strings.Contains(p, "/") && coord != nil {
				canonical := "packages/" + coord.Namespace + "/" + p
				if _, err := rt.HeadAsset(ctx, repo, canonical); err == nil {
					stored = canonical
				} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
					return err
				}
			}
		default:
			continue
		}
		err := spi.ServeAsset(w, r, rt, repo, stored, spi.ServeAssetOptions{AllowPresignRedirect: true})
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	return domain.NotFound("RPM package not found")
}

func writeError(w http.ResponseWriter, err error) {
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if err == nil {
		return
	}
	if e, ok := domain.AsError(err); ok {
		if e.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, e.Message, e.Status)
	} else {
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	base = strings.TrimRight(base, "/") + "/repository/" + repo.Name + "/"
	cfg, _ := readConfig(repo.FormatConfig)
	if cfg.RepodataDepth > 0 {
		base += strings.Repeat("<directory>/", cfg.RepodataDepth)
	}
	config := "[arka]\nname=Arka\nbaseurl=" + base + "\nenabled=1\n"
	out := []spi.ClientSnippet{
		{Title: "/etc/yum.repos.d/arka.repo", Language: "ini", Content: config},
		{Title: "Refresh cache", Language: "bash", Content: "dnf makecache --repo arka"},
	}
	if repo.Type == domain.RepoTypeHosted || repo.Type == "" {
		out = append(out, spi.ClientSnippet{Title: "Upload an RPM", Language: "bash", Content: "curl -fS -u USER:TOKEN --upload-file PACKAGE.rpm " + base + "PACKAGE.rpm"})
	}
	return out
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Index, ".rpm"), Compare: compareEVR}
}
