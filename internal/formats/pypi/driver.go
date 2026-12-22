package pypi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"path"
	"regexp"
	"sort"

	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var (
	pep503NormalizeRe = regexp.MustCompile(`[-_.]+`)
	pep503ValidRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	anchorRe          = regexp.MustCompile(`(?i)<a\s+[^>]*href=["']([^"']+)["'][^>]*>([^<]+)</a>`)
)

// Driver implements spi.FormatDriver for PyPI (PEP 503 Simple Repository API + twine upload, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct {
	cache spi.MetadataFileCache
	gated spi.RevisionCache[gatedLinks]
}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (*Driver) AllowsOverwrite(key string) bool {
	return key == "simple" || strings.HasPrefix(key, "simple/")
}

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "pypi",
		DisplayName: "PyPI",
		Description: "Python Package Index (PEP 503 Simple Repository API & twine upload) for wheels and sdists with Hosted, Proxy, Group, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true, HostedDirectoryDelete: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

// NormalizeName applies PEP 503 package name normalization: collapse [-_.]+ to "-" and lowercase.
func NormalizeName(name string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ""
	}
	return strings.ToLower(pep503NormalizeRe.ReplaceAllString(n, "-"))
}

// ParsePath validates PyPI repository paths and extracts coordinates for package distribution files.
// Standard stored path: packages/{norm}/{version}/{filename}
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	trimmed := strings.TrimSpace(relPath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", nil, domain.InvalidInput("pypi path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return "", nil, domain.InvalidInput("invalid backslash in pypi path")
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", nil, domain.InvalidInput("invalid segment in pypi path")
		}
	}

	// packages/{name}/{version}/{filename}
	if len(segs) == 4 && segs[0] == "packages" {
		norm := NormalizeName(segs[1])
		if !isValidNormalizedName(norm) {
			return "", nil, domain.InvalidInput(fmt.Sprintf("invalid pypi project name %q", segs[1]))
		}
		version := segs[2]
		filename := segs[3]
		cleanPath := fmt.Sprintf("packages/%s/%s/%s", norm, version, filename)
		return cleanPath, buildCoord(norm, version, filename, "", ""), nil
	}

	// simple/ or simple/{project}/
	if segs[0] == "simple" {
		if len(segs) == 1 {
			return "simple", nil, nil
		}
		if len(segs) == 2 {
			norm := NormalizeName(segs[1])
			if !isValidNormalizedName(norm) {
				return "", nil, domain.InvalidInput(fmt.Sprintf("invalid pypi project name %q", segs[1]))
			}
			return "simple/" + norm, nil, nil
		}
		return "", nil, domain.InvalidInput("invalid pypi simple index path")
	}

	cleanPath := path.Clean(trimmed)
	return cleanPath, nil, nil
}

// ImportAsset imports migrated PyPI wheel/sdist assets with normalized PEP 503 coordinates.
func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if contentType == "" {
		contentType = pypiContentType(cleanPath)
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        cleanPath,
		ContentType:    contentType,
		Body:           body,
		Coordinate:     coord,
		ExpectedSHA256: expectedSHA256,
	})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	trimmed := strings.Trim(strings.TrimSpace(req.RelPath), "/")

	// Twine upload: POST /repository/{repo}/
	if r.Method == http.MethodPost && trimmed == "" {
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "pypi upload requires a hosted repository", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		d.serveTwineUpload(w, r, req.Repository, rt)
		return
	}

	cleanPath, coord, err := d.ParsePath(req.RelPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		if cleanPath == "simple" {
			d.serveSimple(w, r, req, "", rt)
			return
		}
		if strings.HasPrefix(cleanPath, "simple/") {
			project := strings.TrimPrefix(cleanPath, "simple/")
			d.serveSimple(w, r, req, project, rt)
			return
		}
		if strings.HasPrefix(cleanPath, "packages/") {
			d.servePackageFile(w, r, req, cleanPath, coord, rt)
			return
		}
		http.Error(w, "pypi resource not found", http.StatusNotFound)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "delete requires a hosted repository", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if err := rt.DeleteAsset(r.Context(), req.Repository, cleanPath); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Driver) serveTwineUpload(w http.ResponseWriter, r *http.Request, repo domain.Repository, rt spi.Runtime) {
	ctx := r.Context()
	if err := r.ParseMultipartForm(256 << 10); err != nil {
		http.Error(w, "invalid multipart/form-data payload", http.StatusBadRequest)
		return
	}

	defer r.MultipartForm.RemoveAll()
	rawName := strings.TrimSpace(r.FormValue("name"))
	normName := NormalizeName(rawName)
	if !isValidNormalizedName(normName) {
		http.Error(w, "missing or invalid package name", http.StatusBadRequest)
		return
	}

	version := strings.TrimSpace(r.FormValue("version"))
	if version == "" || strings.ContainsAny(version, "/\\") || version == "." || version == ".." {
		http.Error(w, "missing or invalid package version", http.StatusBadRequest)
		return
	}

	expectedSHA256 := strings.ToLower(strings.TrimSpace(r.FormValue("sha256_digest")))
	expectedMD5 := strings.ToLower(strings.TrimSpace(r.FormValue("md5_digest")))
	filetype := strings.TrimSpace(r.FormValue("filetype"))
	requiresPython := strings.TrimSpace(r.FormValue("requires_python"))

	file, header, err := r.FormFile("content")
	if err != nil {
		http.Error(w, "missing content file field", http.StatusBadRequest)
		return
	}
	defer file.Close()

	filename := path.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	if filename == "" || filename == "." || filename == ".." {
		http.Error(w, "invalid uploaded filename", http.StatusBadRequest)
		return
	}

	relPath := fmt.Sprintf("packages/%s/%s/%s", normName, version, filename)
	coord := buildCoord(normName, version, filename, filetype, requiresPython)

	asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        relPath,
		ContentType:    pypiContentType(filename),
		Body:           file,
		Coordinate:     coord,
		ExpectedSHA256: expectedSHA256,
		ExpectedMD5:    expectedMD5,
	})
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("OK"))
}

type simpleSource struct {
	repo  domain.Repository
	local []domain.Asset
	index *domain.Asset
	gated []simpleLink
}
type simpleLink struct {
	filename, href, sha256, requiresPython string
	yanked                                 json.RawMessage
}

func (d *Driver) serveSimple(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, project string, rt spi.Runtime) {
	err := d.serveSimpleIndex(w, r, req, project, rt)
	if domain.IsCode(err, domain.ErrCodeConflict) {
		err = d.serveSimpleIndex(w, r, req, project, rt)
	}
	if err != nil {
		writeError(w, err)
	}
}

func (d *Driver) serveSimpleIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, project string, rt spi.Runtime) error {
	ctx, req, err := spi.BeginMetadataCatalog(r.Context(), rt, req)
	if err != nil {
		return err
	}
	r = r.WithContext(ctx)
	members, err := spi.MetadataMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	prefix, upstreamPath := "packages/", simpleIndexPath(project)
	if project != "" {
		prefix += project + "/"
	}
	rev := spi.NewMetadataRevision(req.Repository, upstreamPath)
	var sources []simpleSource
	var nextRelease time.Time
	gatedProject := false
	for _, m := range members {
		rev.Repository(m.Repository)
		assets, err := m.CatalogInventory(ctx, rt, rev, prefix, "simple-assets", nil)
		if err != nil {
			return err
		}
		src := simpleSource{repo: m.Repository, local: assets}
		if age := core.ReleaseWindow(rt, m.Repository); project != "" && age.Minutes != 0 {
			gatedProject = true
			src.local = nil
			key, opts, err := indexOptions(rt, m.Repository, project, true)
			if err != nil {
				return err
			}
			inputCtx := core.WithProxyResourcePath(core.ReleaseEvidenceContext(ctx), key, upstreamPath)
			asset, err := m.Lookup(inputCtx, rt, key, opts)
			if domain.IsCode(err, domain.ErrCodeNotFound) || req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden) {
				continue
			}
			if err != nil {
				core.NoStore(w)
				return err
			}
			gated, err := d.gatedIndex(ctx, inputCtx, rt, req.Repository.Name, m, asset, project, age)
			if err != nil {
				core.NoStore(w)
				return err
			}
			rev.Add("gated", gated.revision)
			src.gated = gated.links
			nextRelease = earlierDeadline(nextRelease, gated.until)
			sources = append(sources, src)
			continue
		}
		// Upstream HTML can advertise arbitrary paths. Scoped views use authorized local assets.
		if m.Repository.Type == domain.RepoTypeProxy && m.Full {
			key, opts, err := indexOptions(rt, m.Repository, project, false)
			if err != nil {
				return err
			}
			a, err := m.Lookup(core.WithProxyResourcePath(ctx, key, upstreamPath), rt, key, opts)
			if err == nil {
				rev.Asset(a)
				src.index = &a
			} else if !domain.IsCode(err, domain.ErrCodeNotFound) &&
				!(req.Repository.Type == domain.RepoTypeGroup && domain.IsCode(err, domain.ErrCodeForbidden)) {
				return err
			}
		}
		sources = append(sources, src)
	}
	if !nextRelease.IsZero() && !time.Now().Before(nextRelease) {
		return domain.Conflict("PyPI release window changed during read")
	}
	cacheKey := rev.Key()
	if key, expiry, ok := spi.MetadataCatalogCacheKey(ctx, rev); ok {
		cacheKey = key
		nextRelease = earlierDeadline(nextRelease, expiry)
	}
	file, err := d.cache.FileUntil(ctx, cacheKey, nextRelease, func() ([]byte, error) {
		projects := make(map[string]struct{})
		links := make(map[string]simpleLink)
		add := func(l simpleLink) {
			if _, ok := links[l.filename]; !ok && l.filename != "" {
				links[l.filename] = l
			}
		}
		for _, src := range sources {
			for _, link := range src.gated {
				add(link)
			}
			for _, a := range src.local {
				if project == "" {
					if p := extractProjectFromAssetPath(a.Path); p != "" {
						projects[p] = struct{}{}
					}
				} else {
					add(simpleLink{filename: path.Base(a.Path), href: "/repository/" + req.Repository.Name + "/" + a.Path, sha256: a.SHA256})
				}
			}
			if src.index == nil {
				continue
			}
			inputCtx := core.WithProxyResourcePath(ctx, src.index.Path, upstreamPath)
			raw, err := spi.ReadMetadataInput(inputCtx, rt, src.repo, *src.index, 16<<20)
			if err != nil {
				return nil, err
			}
			if project != "" {
				upstreamLinks, _, err := matureLinks(raw, req.Repository.Name, project, core.ReleaseAge{})
				if err != nil {
					return nil, err
				}
				for _, l := range upstreamLinks {
					add(l)
				}
				continue
			}
			for _, match := range anchorRe.FindAllStringSubmatch(string(raw), -1) {
				norm := NormalizeName(html.UnescapeString(strings.TrimSpace(match[2])))
				if isValidNormalizedName(norm) {
					projects[norm] = struct{}{}
				}
			}
		}
		if project == "" {
			return renderRoot(projects), nil
		}
		if len(links) == 0 {
			if gatedProject {
				return nil, &domain.Error{Code: domain.ErrCodeQuarantined, Status: 404, Message: "no mature files for this PyPI project"}
			}
			return nil, domain.NotFound("pypi project not found")
		}
		return renderProject(project, links), nil
	})
	if err != nil {
		return err
	}
	if err := spi.CheckMetadataCatalog(ctx); err != nil {
		return err
	}
	if !nextRelease.IsZero() && !time.Now().Before(nextRelease) {
		return domain.Conflict("PyPI release window changed during read")
	}
	file.Serve(w, r, "text/html; charset=utf-8")
	return nil
}

func renderRoot(projectSet map[string]struct{}) []byte {
	projects := make([]string, 0, len(projectSet))
	for p := range projectSet {
		projects = append(projects, p)
	}
	sort.Strings(projects)

	var buf bytes.Buffer
	buf.WriteString("<!DOCTYPE html>\n<html>\n<head>\n<meta name=\"pypi:repository-version\" content=\"1.0\">\n<title>Simple Index</title>\n</head>\n<body>\n")
	for _, p := range projects {
		escaped := html.EscapeString(p)
		fmt.Fprintf(&buf, "<a href=\"%s/\">%s</a><br/>\n", escaped, escaped)
	}
	buf.WriteString("</body>\n</html>\n")

	return buf.Bytes()
}
func renderProject(normProject string, seen map[string]simpleLink) []byte {
	links := make([]simpleLink, 0, len(seen))
	for _, l := range seen {
		links = append(links, l)
	}
	sort.Slice(links, func(i, j int) bool { return links[i].filename < links[j].filename })

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "<!DOCTYPE html>\n<html>\n<head>\n<meta name=\"pypi:repository-version\" content=\"1.0\">\n<title>Links for %s</title>\n</head>\n<body>\n<h1>Links for %s</h1>\n",
		html.EscapeString(normProject), html.EscapeString(normProject))
	for _, l := range links {
		href := l.href
		if l.sha256 != "" && !strings.Contains(href, "#sha256=") {
			href = href + "#sha256=" + l.sha256
		}
		fmt.Fprintf(&buf, "<a href=\"%s\"", html.EscapeString(href))
		if l.requiresPython != "" {
			fmt.Fprintf(&buf, " data-requires-python=\"%s\"", html.EscapeString(l.requiresPython))
		}
		if len(l.yanked) > 0 && string(l.yanked) != "false" && string(l.yanked) != "null" {
			var reason string
			_ = json.Unmarshal(l.yanked, &reason)
			fmt.Fprintf(&buf, " data-yanked=\"%s\"", html.EscapeString(reason))
		}
		fmt.Fprintf(&buf, ">%s</a><br/>\n", html.EscapeString(l.filename))
	}
	buf.WriteString("</body>\n</html>\n")

	return buf.Bytes()
}

func (d *Driver) servePackageFile(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, cleanPath, rt)
	case domain.RepoTypeProxy:
		if !d.tryProxy(w, r, req.Repository, cleanPath, coord, rt) {
			http.Error(w, "pypi package file not found", http.StatusNotFound)
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted {
				if _, err := rt.HeadAsset(ctx, m, cleanPath); err == nil {
					d.serveLocal(w, r, m, cleanPath, rt)
					return
				}
			} else if m.Type == domain.RepoTypeProxy {
				if d.tryProxy(w, r, m, cleanPath, coord, rt) {
					return
				}
			}
		}
		http.Error(w, "pypi package file not found", http.StatusNotFound)
	}
}

func (d *Driver) tryProxy(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
	opts := spi.ProxyCacheOptions{Coordinate: coord, ContentType: pypiContentType(cleanPath)}
	ctx := r.Context()
	age := core.ReleaseWindow(rt, repo)
	project := extractProjectFromAssetPath(cleanPath)
	if age.Minutes != 0 {
		f, err := releaseFile(ctx, rt, repo, cleanPath, age)
		if err != nil {
			core.NoStore(w)
			writeError(w, err)
			return true
		}
		opts.Fetch = fileFetch(rt, project, f)
		opts.ExpectedSHA256 = f.Hashes.SHA256
	} else if cleanPath == filePath(project, path.Base(cleanPath)) || core.PolicyFor(rt, repo).RemoteIndexPath != "" {
		opts.Fetch = func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
			f, err := releaseFile(ctx, rt, repo, rel, age)
			if err != nil {
				return nil, err
			}
			up, err := fileFetch(rt, project, f)(ctx, repo, rel)
			if err == nil {
				up.ExpectedSHA256 = f.Hashes.SHA256
			}
			return up, err
		}
	}
	if opts.Fetch != nil {
		ctx = core.ReleaseEvidenceContext(ctx)
	}
	asset, found, err := spi.ResolveProxyAsset(ctx, rt, repo, cleanPath, opts)
	if found && opts.ExpectedSHA256 != "" && !strings.EqualFold(opts.ExpectedSHA256, asset.SHA256) {
		core.NoStore(w)
		writeError(w, domain.ChecksumMismatch("cached wheel digest differs from project index"))
		return true
	}
	if err != nil {
		writeError(w, err)
		return true
	}
	if !found {
		return false
	}
	d.serveLocal(w, r, repo, cleanPath, rt)
	return true
}

func (d *Driver) serveLocal(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) {
	if err := spi.ServeAsset(w, r, rt, repo, cleanPath, spi.ServeAssetOptions{AllowPresignRedirect: true}); err != nil {
		writeError(w, err)
	}
}

func (d *Driver) ClientSnippets(baseURL string, repo domain.Repository) []spi.ClientSnippet {
	trimmed := strings.TrimRight(baseURL, "/")
	repoURL := fmt.Sprintf("%s/repository/%s/", trimmed, repo.Name)
	simpleURL := repoURL + "simple/"

	snippets := []spi.ClientSnippet{
		{
			Title:       "pip.conf (PEP 503 Simple Index)",
			Language:    "ini",
			Description: "Configure pip to install packages from this Arka PyPI repository.",
			Content: fmt.Sprintf(`[global]
index-url = %s`, simpleURL),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       ".pypirc & twine upload",
			Language:    "ini",
			Description: "Configure ~/.pypirc and upload wheels/sdists with twine.",
			Content: fmt.Sprintf(`[distutils]
index-servers =
    arka

[arka]
repository = %s
username = YOUR_USERNAME
password = YOUR_ARKA_API_TOKEN

# Upload built distributions:
# twine upload --repository arka dist/*`, repoURL),
		})
	}
	return snippets
}

// --- Helpers ---

func isValidNormalizedName(norm string) bool {
	return norm != "" && pep503ValidRe.MatchString(norm)
}

func extractProjectFromAssetPath(assetPath string) string {
	trimmed := strings.TrimPrefix(assetPath, "packages/")
	if trimmed == assetPath {
		return ""
	}
	idx := strings.IndexByte(trimmed, '/')
	if idx <= 0 {
		return ""
	}
	norm := NormalizeName(trimmed[:idx])
	if !isValidNormalizedName(norm) {
		return ""
	}
	return norm
}

func buildCoord(normName, version, filename, filetype, requiresPython string) *spi.Coordinate {
	var python, abi, platform string
	if stem, ok := strings.CutSuffix(filename, ".whl"); ok {
		parts := strings.Split(stem, "-")
		if n := len(parts); n >= 5 {
			python, abi, platform = parts[n-3], parts[n-2], parts[n-1]
		}
	}
	attrs, _ := json.Marshal(struct {
		Python         string `json:"python,omitempty"`
		ABI            string `json:"abi,omitempty"`
		Platform       string `json:"platform,omitempty"`
		Name           string `json:"name"`
		Version        string `json:"version"`
		Filename       string `json:"filename,omitempty"`
		Filetype       string `json:"filetype,omitempty"`
		RequiresPython string `json:"requiresPython,omitempty"`
	}{
		Python: python, ABI: abi, Platform: platform, Name: normName,
		Version:        version,
		Filename:       filename,
		Filetype:       filetype,
		RequiresPython: requiresPython,
	})
	return &spi.Coordinate{
		Namespace:         "",
		Name:              normName,
		Version:           version,
		VariantAttributes: attrs,
	}
}

func pypiContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".whl"):
		return "application/zip"
	case strings.HasSuffix(p, ".tar.gz"), strings.HasSuffix(p, ".tgz"):
		return "application/gzip"
	case strings.HasSuffix(p, ".zip"):
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

func writeError(w http.ResponseWriter, err error) {
	if domain.IsCode(err, domain.ErrCodeQuarantined) {
		core.NoStore(w)
	}
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: func(path string) spi.AssetRole {
		if strings.HasPrefix(path, "simple/") || path == "simple" {
			return spi.Index
		}
		if strings.HasSuffix(path, ".whl") {
			return spi.Variant
		}
		return spi.Primary
	}, Compare: comparePython, FileAttributes: true}
}
