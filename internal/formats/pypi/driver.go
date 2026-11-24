package pypi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var (
	pep503NormalizeRe = regexp.MustCompile(`[-_.]+`)
	pep503ValidRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	anchorRe          = regexp.MustCompile(`(?i)<a\s+[^>]*href=["']([^"']+)["'][^>]*>([^<]+)</a>`)
)

// Driver implements spi.FormatDriver for PyPI (PEP 503 Simple Repository API + twine upload, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "pypi",
		DisplayName: "PyPI",
		Description: "Python Package Index (PEP 503 Simple Repository API & twine upload) for wheels and sdists with Hosted, Proxy, Group, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true,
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
			d.serveSimpleRoot(w, r, req, rt)
			return
		}
		if strings.HasPrefix(cleanPath, "simple/") {
			project := strings.TrimPrefix(cleanPath, "simple/")
			d.serveSimpleProject(w, r, req, project, rt)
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
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, "invalid multipart/form-data payload", http.StatusBadRequest)
		return
	}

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

	payload, err := io.ReadAll(file)
	if err != nil {
		http.Error(w, "failed to read uploaded file", http.StatusBadRequest)
		return
	}

	// Verify SHA-256 explicitly in addition to passing ExpectedSHA256 to runtime.
	sum256 := sha256.Sum256(payload)
	gotSHA256 := hex.EncodeToString(sum256[:])
	if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, gotSHA256) {
		writeError(w, domain.ChecksumMismatch(fmt.Sprintf("sha256_digest mismatch: expected %s, got %s", expectedSHA256, gotSHA256)))
		return
	}

	relPath := fmt.Sprintf("packages/%s/%s/%s", normName, version, filename)
	coord := buildCoord(normName, version, filename, filetype, requiresPython)

	asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        relPath,
		ContentType:    pypiContentType(filename),
		Body:           bytes.NewReader(payload),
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

func (d *Driver) serveSimpleRoot(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	ctx := r.Context()
	projectSet := make(map[string]struct{})

	collectLocal := func(repo domain.Repository) error {
		assets, err := rt.ListAssets(ctx, repo.ID, "packages/", 10000)
		if err != nil {
			return err
		}
		for _, a := range assets {
			if proj := extractProjectFromAssetPath(a.Path); proj != "" {
				projectSet[proj] = struct{}{}
			}
		}
		return nil
	}

	collectProxy := func(repo domain.Repository) {
		_ = collectLocal(repo)
		up, err := rt.FetchUpstream(ctx, repo, "simple/")
		if err != nil {
			return
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, 16<<20))
		if err != nil {
			return
		}
		for _, match := range anchorRe.FindAllStringSubmatch(string(raw), -1) {
			if len(match) >= 3 {
				norm := NormalizeName(html.UnescapeString(strings.TrimSpace(match[2])))
				if isValidNormalizedName(norm) {
					projectSet[norm] = struct{}{}
				}
			}
		}
	}

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		if err := collectLocal(req.Repository); err != nil {
			writeError(w, err)
			return
		}
	case domain.RepoTypeProxy:
		collectProxy(req.Repository)
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		for _, m := range members {
			switch m.Type {
			case domain.RepoTypeHosted:
				_ = collectLocal(m)
			case domain.RepoTypeProxy:
				collectProxy(m)
			}
		}
	}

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

	writeHTML(w, r, buf.Bytes())
}

type simpleLink struct {
	filename string
	href     string
	sha256   string
}

func (d *Driver) serveSimpleProject(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, normProject string, rt spi.Runtime) {
	ctx := r.Context()
	prefix := fmt.Sprintf("packages/%s/", normProject)
	seen := make(map[string]simpleLink)

	addLink := func(link simpleLink) {
		if link.filename == "" {
			return
		}
		if _, exists := seen[link.filename]; !exists {
			seen[link.filename] = link
		}
	}

	collectLocal := func(repo domain.Repository) error {
		assets, err := rt.ListAssets(ctx, repo.ID, prefix, 10000)
		if err != nil {
			return err
		}
		sort.Slice(assets, func(i, j int) bool { return assets[i].Path < assets[j].Path })
		for _, a := range assets {
			fname := path.Base(a.Path)
			href := fmt.Sprintf("/repository/%s/%s", req.Repository.Name, a.Path)
			addLink(simpleLink{
				filename: fname,
				href:     href,
				sha256:   a.SHA256,
			})
		}
		return nil
	}

	collectProxy := func(repo domain.Repository) {
		// Always check local cached assets first, then supplement from upstream simple index.
		_ = collectLocal(repo)
		up, err := rt.FetchUpstream(ctx, repo, fmt.Sprintf("simple/%s/", normProject))
		if err != nil {
			return
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, 16<<20))
		if err != nil {
			return
		}
		for _, link := range parseUpstreamSimpleLinks(string(raw), req.Repository.Name, normProject) {
			addLink(link)
		}
	}

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		if err := collectLocal(req.Repository); err != nil {
			writeError(w, err)
			return
		}
	case domain.RepoTypeProxy:
		collectProxy(req.Repository)
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		for _, m := range members {
			switch m.Type {
			case domain.RepoTypeHosted:
				_ = collectLocal(m)
			case domain.RepoTypeProxy:
				collectProxy(m)
			}
		}
	}

	if len(seen) == 0 {
		http.Error(w, "pypi project not found", http.StatusNotFound)
		return
	}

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
		fmt.Fprintf(&buf, "<a href=\"%s\">%s</a><br/>\n", html.EscapeString(href), html.EscapeString(l.filename))
	}
	buf.WriteString("</body>\n</html>\n")

	writeHTML(w, r, buf.Bytes())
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
	ctx := r.Context()
	if _, err := rt.HeadAsset(ctx, repo, cleanPath); err == nil {
		d.serveLocal(w, r, repo, cleanPath, rt)
		return true
	}
	up, err := rt.FetchUpstream(ctx, repo, cleanPath)
	if err != nil {
		return false
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return false
	}
	ct := up.ContentType
	if ct == "" {
		ct = pypiContentType(cleanPath)
	}
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   repo,
		RelPath:      cleanPath,
		ContentType:  ct,
		Body:         up.Body,
		Coordinate:   coord,
		UpstreamETag: up.ETag,
		IsProxyCache: true,
	})
	if err != nil {
		return false
	}
	d.serveLocal(w, r, repo, cleanPath, rt)
	return true
}

func (d *Driver) serveLocal(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) {
	if r.Method == http.MethodHead {
		asset, err := rt.HeadAsset(r.Context(), repo, cleanPath)
		if err != nil {
			writeError(w, err)
			return
		}
		setHeaders(w, asset)
		w.WriteHeader(http.StatusOK)
		return
	}
	asset, rc, err := rt.GetAsset(r.Context(), repo, cleanPath)
	if err != nil {
		writeError(w, err)
		return
	}
	defer rc.Close()
	setHeaders(w, asset)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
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

func parseUpstreamSimpleLinks(body, targetRepoName, normProject string) []simpleLink {
	matches := anchorRe.FindAllStringSubmatch(body, -1)
	out := make([]simpleLink, 0, len(matches))
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		rawHref := html.UnescapeString(strings.TrimSpace(m[1]))
		filename := html.UnescapeString(strings.TrimSpace(m[2]))
		if filename == "" {
			continue
		}

		u, err := url.Parse(rawHref)
		if err != nil {
			continue
		}
		var sha string
		if strings.HasPrefix(u.Fragment, "sha256=") {
			sha = strings.TrimPrefix(u.Fragment, "sha256=")
		}

		// Map upstream package path into /repository/{repo}/packages/...
		var pkgRel string
		if idx := strings.Index(u.Path, "packages/"); idx >= 0 {
			pkgRel = u.Path[idx:]
		} else {
			pkgRel = fmt.Sprintf("packages/%s/upstream/%s", normProject, path.Base(filename))
		}
		href := fmt.Sprintf("/repository/%s/%s", targetRepoName, strings.TrimLeft(pkgRel, "/"))
		out = append(out, simpleLink{
			filename: filename,
			href:     href,
			sha256:   sha,
		})
	}
	return out
}

func buildCoord(normName, version, filename, filetype, requiresPython string) *spi.Coordinate {
	attrs, _ := json.Marshal(struct {
		Name           string `json:"name"`
		Version        string `json:"version"`
		Filename       string `json:"filename,omitempty"`
		Filetype       string `json:"filetype,omitempty"`
		RequiresPython string `json:"requiresPython,omitempty"`
	}{
		Name:           normName,
		Version:        version,
		Filename:       filename,
		Filetype:       filetype,
		RequiresPython: requiresPython,
	})
	return &spi.Coordinate{
		Namespace:  "",
		Name:       normName,
		Version:    version,
		Attributes: attrs,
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

func setHeaders(w http.ResponseWriter, asset domain.Asset) {
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	if asset.SHA256 != "" {
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA256))
		w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	}
	if asset.SHA1 != "" {
		w.Header().Set("X-Checksum-Sha1", asset.SHA1)
	}
	if asset.MD5 != "" {
		w.Header().Set("X-Checksum-Md5", asset.MD5)
	}
}

func writeHTML(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func writeError(w http.ResponseWriter, err error) {
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		http.Error(w, de.Message, de.Status)
		return
	}
	http.Error(w, "internal server error", http.StatusInternalServerError)
}
