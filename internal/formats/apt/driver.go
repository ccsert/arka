package apt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const debType = "application/vnd.debian.binary-package"

type Driver struct {
	cache         spi.MetadataFileCache
	controls      spi.RevisionCache[control]
	axes          spi.RevisionCache[releaseAxes]
	releases      spi.RevisionCache[releaseBundle]
	groupReleases spi.RevisionCache[preparedIndex]
	now           func() time.Time
}

var (
	_ spi.FormatDriver      = (*Driver)(nil)
	_ spi.ReindexableFormat = (*Driver)(nil)
)

func (*Driver) AllowsOverwrite(key string) bool {
	if !strings.HasPrefix(key, "dists/") {
		return false
	}
	i := strings.LastIndex(key, "/")
	switch key[i+1:] {
	case "Release", "InRelease", "Release.gpg", "Packages", "Packages.gz", "Sources", "Sources.gz":
		return true
	}
	return false
}

func New() *Driver { return &Driver{now: time.Now} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "apt", DisplayName: "APT (Debian)",
		Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

type config struct {
	Distribution             string   `json:"distribution"`
	Distributions            []string `json:"distributions"`
	Components               []string `json:"components"`
	Architectures            []string `json:"architectures"`
	SignatureRefreshSeconds  int      `json:"aptSignatureRefreshSeconds"`
	SignatureValiditySeconds int      `json:"aptSignatureValiditySeconds"`
}

func readConfig(raw json.RawMessage) (config, error) {
	var cfg config
	if len(raw) > 0 && json.Unmarshal(raw, &cfg) != nil {
		return cfg, domain.InvalidInput("invalid APT repository configuration")
	}
	if cfg.Distribution != "" {
		cfg.Distributions = append(cfg.Distributions, cfg.Distribution)
	}
	for _, values := range [][]string{cfg.Distributions, cfg.Components, cfg.Architectures} {
		for _, value := range values {
			if !slug.MatchString(value) {
				return cfg, domain.InvalidInput("invalid APT distribution, component or architecture")
			}
		}
	}
	if cfg.SignatureRefreshSeconds == 0 {
		return cfg, nil
	}
	if cfg.SignatureRefreshSeconds < 60 || cfg.SignatureRefreshSeconds > 604800 {
		return cfg, domain.InvalidInput("APT signature refresh interval must be between 60 and 604800 seconds")
	}
	if cfg.SignatureValiditySeconds == 0 {
		cfg.SignatureValiditySeconds = max(86400, 3*cfg.SignatureRefreshSeconds)
	}
	if cfg.SignatureValiditySeconds <= cfg.SignatureRefreshSeconds || cfg.SignatureValiditySeconds > 2592000 {
		return cfg, domain.InvalidInput("APT signature validity must exceed the refresh interval and be at most 2592000 seconds")
	}
	return cfg, nil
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

func debCoordinate(c control) *spi.Coordinate {
	if !c.valid() {
		return nil
	}
	attrs, _ := json.Marshal(c)
	return &spi.Coordinate{Name: c["package"], Version: c["version"], Namespace: c["architecture"], Attributes: attrs}
}

func (*Driver) ParsePath(p string) (string, *spi.Coordinate, error) {
	if !validPath(p) {
		return "", nil, domain.InvalidInput("invalid APT path")
	}
	return p, debCoordinate(filenameControl(p)), nil
}

func explicitComponent(p string) (string, bool) {
	parts := strings.SplitN(p, "/", 3)
	if len(parts) == 3 && parts[0] == "pool" && slug.MatchString(parts[1]) {
		return parts[1], true
	}
	return "", false
}

func poolComponent(p string) string {
	if c, ok := explicitComponent(p); ok {
		return c
	}
	return "main"
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, p, contentType string, body io.Reader, sha string) (domain.Asset, error) {
	if p != "" {
		if _, _, err := d.ParsePath(p); err != nil {
			return domain.Asset{}, err
		}
	}
	if p != "" && !strings.HasSuffix(p, ".deb") {
		return domain.Asset{}, domain.InvalidInput("APT import requires a .deb package")
	}
	var consumed bytes.Buffer
	c, err := readDeb(io.TeeReader(body, &consumed), p)
	if err != nil {
		return domain.Asset{}, err
	}
	if _, explicit := explicitComponent(p); !explicit {
		name := c["package"]
		prefix := name[:1]
		if strings.HasPrefix(name, "lib") && len(name) >= 4 {
			prefix = name[:4]
		}
		p = fmt.Sprintf("pool/main/%s/%s/%s_%s_%s.deb", prefix, name, name, c["version"], c["architecture"])
	}
	if contentType == "" {
		contentType = debType
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: p, ContentType: contentType,
		Body: io.MultiReader(&consumed, body), Coordinate: debCoordinate(c), ExpectedSHA256: sha})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	p := req.RelPath
	if p != "" {
		if _, _, err := d.ParsePath(p); err != nil {
			writeError(w, err)
			return
		}
	}
	deb := strings.HasSuffix(p, ".deb")
	pool := deb && strings.HasPrefix(p, "pool/")
	ctx := r.Context()
	switch r.Method {
	case http.MethodPut, http.MethodPost, http.MethodDelete:
		valid := r.Method == http.MethodPut && deb && (pool || !strings.Contains(p, "/")) ||
			r.Method == http.MethodPost && p == "" || r.Method == http.MethodDelete && pool
		if !valid || req.Repository.Type != domain.RepoTypeHosted {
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
		if p == "" {
			_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Disposition"))
			p = params["filename"]
			if p != "" && path.Base(p) != p {
				writeError(w, domain.InvalidInput("invalid Debian upload filename"))
				return
			}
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
		if deb {
			writeError(w, serveDeb(w, r, req, rt))
			return
		}
		err := d.serveIndex(w, r, req, rt)
		if domain.IsCode(err, domain.ErrCodeConflict) {
			err = d.serveIndex(w, r, req, rt)
		}
		writeError(w, err)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func repositories(ctx context.Context, req spi.ProtocolRequest, rt spi.Runtime) ([]domain.Repository, error) {
	if req.Repository.Type == domain.RepoTypeGroup {
		return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
	}
	return []domain.Repository{req.Repository}, nil
}

func serveDeb(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) error {
	ctx, p := r.Context(), req.RelPath
	members, err := repositories(ctx, req, rt)
	if err != nil {
		return err
	}
	for _, repo := range members {
		if repo.Type == domain.RepoTypeProxy {
			_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, p, spi.ProxyCacheOptions{
				ContentType: debType, Coordinate: debCoordinate(filenameControl(p)),
				UpstreamPaths: []string{(&url.URL{Path: p}).EscapedPath()},
			})
			if err != nil {
				return err
			}
			if !found {
				continue
			}
		}
		if repo.Type == domain.RepoTypeHosted || repo.Type == domain.RepoTypeProxy {
			err := spi.ServeAsset(w, r, rt, repo, p, spi.ServeAssetOptions{AllowPresignRedirect: true})
			if !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
		}
	}
	return domain.NotFound("Debian package not found")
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
	base = strings.TrimRight(base, "/") + "/repository/" + repo.Name
	cfg, _ := readConfig(repo.FormatConfig)
	dist, comp := "stable", "main"
	if len(cfg.Distributions) > 0 {
		dist = cfg.Distributions[0]
	}
	if len(cfg.Components) > 0 {
		comp = strings.Join(cfg.Components, " ")
	}
	options := ""
	if repo.Type != domain.RepoTypeProxy {
		options = "[trusted=yes] "
	}
	out := []spi.ClientSnippet{
		{Title: "/etc/apt/sources.list.d/arka.list", Language: "text", Content: "deb " + options + base + " " + dist + " " + comp},
		{Title: "Install a package", Language: "bash", Content: "apt-get update && apt-get install PACKAGE"},
	}
	if repo.Type == domain.RepoTypeHosted || repo.Type == "" {
		out = append(out, spi.ClientSnippet{Title: "Upload a Debian package", Language: "bash", Content: "curl -fS -u USER:TOKEN --upload-file PACKAGE.deb " + base + "/PACKAGE.deb"})
	}
	return out
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Index, ".deb"), Compare: compareDebian}
}
