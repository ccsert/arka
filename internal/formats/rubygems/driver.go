package rubygems

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"unicode"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.ReindexableFormat = (*Driver)(nil)

func (*Driver) AllowsOverwrite(key string) bool {
	return indexRoute(key) && !strings.HasPrefix(key, "quick/")
}

func New() *Driver { return &Driver{} }

func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "rubygems", DisplayName: "RubyGems",
		Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

func (*Driver) ValidateConfig(json.RawMessage) error { return nil }

func (*Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parts := strings.Split(relPath, "/")
	for _, part := range parts {
		if part == "" || part == "." || strings.Contains(part, "..") || strings.Contains(part, "\\") || strings.ContainsFunc(part, unicode.IsControl) {
			return "", nil, domain.InvalidInput("invalid RubyGems path")
		}
	}
	if parts[0] != "gems" {
		return relPath, nil, nil
	}
	if len(parts) != 2 || !strings.HasSuffix(parts[1], ".gem") {
		return "", nil, domain.InvalidInput("invalid gem filename")
	}
	base := strings.TrimSuffix(parts[1], ".gem")
	for i := strings.LastIndexByte(base, '-'); i > 0; i = strings.LastIndexByte(base[:i], '-') {
		name, suffix := base[:i], base[i+1:]
		version, platform, native := strings.Cut(suffix, "-")
		if validName(name) && validVersion(version) && (!native || validPlatform(platform)) {
			if !native {
				platform = "ruby"
			}
			attrs, _ := json.Marshal(struct {
				Platform string `json:"platform"`
			}{platform})
			return relPath, &spi.Coordinate{Name: name, Version: version, VariantAttributes: attrs}, nil
		}
	}
	return "", nil, domain.InvalidInput("invalid gem filename")
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	clean, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if coord != nil || strings.HasSuffix(clean, ".gem") {
		asset, _, err := storeGem(ctx, rt, repo, body, "", expectedSHA256)
		return asset, err
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: clean, ContentType: contentType,
		Body: body, ExpectedSHA256: expectedSHA256})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	clean, coord, err := d.ParsePath(req.RelPath)
	if err != nil {
		writeError(w, err)
		return
	}
	perm := domain.PermRead
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost, http.MethodPut, http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "mutation requires a hosted repository", http.StatusMethodNotAllowed)
			return
		}
		perm = domain.PermWrite
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := rt.Authorize(r.Context(), req.Principal, req.Repository, perm); err != nil {
		writeError(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if coord != nil {
			err = serveGem(w, r, rt, req, clean, coord)
		} else {
			err = serveIndex(w, r, rt, req, clean)
		}
	case http.MethodDelete:
		switch {
		case coord != nil:
		case clean == "api/v1/gems/yank":
			clean, err = yankPath(w, r)
		default:
			err = domain.NotFound("gem not found")
		}
		if err == nil {
			err = rt.DeleteAsset(r.Context(), req.Repository, clean)
		}
		if err == nil {
			w.WriteHeader(http.StatusOK)
		}
	case http.MethodPost, http.MethodPut:
		if (r.Method == http.MethodPost && clean != "api/v1/gems") || (r.Method == http.MethodPut && coord == nil) {
			err = domain.NotFound("gem upload route not found")
			break
		}
		expected := ""
		if coord != nil {
			expected = clean
		}
		var asset domain.Asset
		var spec gemspec
		asset, spec, err = storeGem(r.Context(), rt, req.Repository, r.Body, expected, "")
		if err == nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Checksum-Sha256", asset.SHA256)
			_, _ = fmt.Fprintf(w, "Successfully registered gem: %s (%s)\n", spec.Name, spec.versionID())
		}
	}
	if err != nil {
		writeError(w, err)
	}
}

func yankPath(w http.ResponseWriter, r *http.Request) (string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	// net/http only reads URL-encoded bodies automatically for POST, PUT and PATCH.
	formRequest := r.Clone(r.Context())
	formRequest.Method = http.MethodPost
	if err := formRequest.ParseForm(); err != nil {
		return "", domain.InvalidInput("invalid gem yank parameters")
	}
	spec := gemspec{Name: formRequest.Form.Get("gem_name"), Version: formRequest.Form.Get("version"), Platform: formRequest.Form.Get("platform")}
	if !validName(spec.Name) || !validVersion(spec.Version) || (spec.Platform != "" && !validPlatform(spec.Platform)) {
		return "", domain.InvalidInput("invalid gem yank parameters")
	}
	spec.Version = strings.Replace(spec.Version, "-", ".pre.", 1)
	return spec.assetPath(), nil
}

func storeGem(ctx context.Context, rt spi.Runtime, repo domain.Repository, body io.Reader, expectedPath, sha string) (domain.Asset, gemspec, error) {
	f, err := os.CreateTemp("", "arka-rubygems-*")
	if err != nil {
		return domain.Asset{}, gemspec{}, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	size, err := io.Copy(f, io.LimitReader(body, maxGemBytes+1))
	if err != nil {
		return domain.Asset{}, gemspec{}, err
	}
	if size > maxGemBytes {
		return domain.Asset{}, gemspec{}, &domain.Error{Code: domain.ErrCodeInvalidInput, Status: 413, Message: "gem archive too large"}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, gemspec{}, err
	}
	spec, err := readSpec(f, true)
	if err != nil {
		return domain.Asset{}, gemspec{}, err
	}
	if expectedPath != "" && expectedPath != spec.assetPath() {
		return domain.Asset{}, gemspec{}, domain.InvalidInput("gem filename does not match gemspec")
	}
	attrs, err := json.Marshal(spec)
	if err != nil {
		return domain.Asset{}, gemspec{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return domain.Asset{}, gemspec{}, err
	}
	asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: spec.assetPath(), ContentType: "application/octet-stream",
		Body: f, Coordinate: &spi.Coordinate{Name: spec.Name, Version: spec.Version, VariantAttributes: attrs}, ExpectedSHA256: sha})
	return asset, spec, err
}

func members(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest) ([]domain.Repository, error) {
	if req.Repository.Type == domain.RepoTypeGroup {
		return rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
	}
	return []domain.Repository{req.Repository}, nil
}

func serveGem(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, filename string, coord *spi.Coordinate) error {
	repos, err := members(r.Context(), rt, req)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if repo.Type == domain.RepoTypeProxy {
			_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, filename, spi.ProxyCacheOptions{
				Coordinate: coord, ContentType: "application/octet-stream",
			})
			if err != nil {
				return err
			}
			if !found {
				continue
			}
		}
		opts := spi.ServeAssetOptions{AllowPresignRedirect: true, ContentTypeOverride: "application/octet-stream"}
		if err := spi.ServeAsset(w, r, rt, repo, filename, opts); !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}
	}
	return domain.NotFound("gem not found")
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := strings.TrimRight(base, "/") + "/repository/" + url.PathEscape(repo.Name) + "/"
	return []spi.ClientSnippet{
		{Title: "Gemfile source", Language: "ruby", Content: "source " + fmt.Sprintf("%q", root)},
		{Title: "Publish a gem", Language: "bash", Content: "GEM_HOST_API_KEY='<token>' gem push --host '" + root + "' package.gem"},
		{Title: "Bundler credentials", Language: "bash", Content: "bundle config set --local '" + root + "' '<username>:<token>'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Index, ".gem"), Compare: compareVersion, FileAttributes: true}
}
