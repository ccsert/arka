package golang

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/core"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Driver implements spi.FormatDriver for Go Modules (GOPROXY protocol, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "go",
		DisplayName: "Go Modules",
		Description: "Go Module Proxy (GOPROXY protocol) with case-encoded paths, dynamic /@v/list and /@latest synthesis, Hosted, Proxy, Group, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true, HostedDirectoryDelete: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

type routeKind int

const (
	routeInvalid routeKind = iota
	routeList
	routeLatest
	routeInfo
	routeMod
	routeZip
	routeSumDB
)

type parsedGoPath struct {
	kind          routeKind
	cleanPath     string
	escapedModule string
	modulePath    string
	escapedVer    string
	version       string
}

// EscapePath encodes uppercase ASCII letters A-Z as !a-!z per the GOPROXY specification.
func EscapePath(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			b.WriteByte(c + ('a' - 'A'))
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// UnescapePath validates and decodes a GOPROXY case-encoded path or version.
// Raw uppercase ASCII letters and malformed ! sequences are rejected.
func UnescapePath(escaped string) (string, error) {
	if escaped == "" {
		return "", domain.InvalidInput("empty case-encoded go module path")
	}
	var b strings.Builder
	b.Grow(len(escaped))
	for i := 0; i < len(escaped); i++ {
		c := escaped[i]
		if c >= 'A' && c <= 'Z' {
			return "", domain.InvalidInput(fmt.Sprintf("unescaped uppercase letter %q in go module path %q", c, escaped))
		}
		if c == '!' {
			i++
			if i >= len(escaped) {
				return "", domain.InvalidInput(fmt.Sprintf("trailing '!' in go module path %q", escaped))
			}
			next := escaped[i]
			if next < 'a' || next > 'z' {
				return "", domain.InvalidInput(fmt.Sprintf("invalid case escape '!%c' in go module path %q", next, escaped))
			}
			b.WriteByte(next - ('a' - 'A'))
			continue
		}
		b.WriteByte(c)
	}
	return b.String(), nil
}

func parseGoRoute(relPath string) (parsedGoPath, error) {
	trimmed := strings.TrimSpace(relPath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return parsedGoPath{}, domain.InvalidInput("go proxy path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return parsedGoPath{}, domain.InvalidInput("backslashes are not allowed in go proxy path")
	}

	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return parsedGoPath{}, domain.InvalidInput("invalid path segment in go proxy path")
		}
	}
	if route, ok := parseSumDBRoute(trimmed); ok {
		return route, nil
	}

	// Find @latest or @v marker.
	if segs[len(segs)-1] == "@latest" {
		if len(segs) < 2 {
			return parsedGoPath{}, domain.InvalidInput("missing module path before @latest")
		}
		escMod := strings.Join(segs[:len(segs)-1], "/")
		modPath, err := validateAndUnescapeModule(escMod)
		if err != nil {
			return parsedGoPath{}, err
		}
		return parsedGoPath{
			kind:          routeLatest,
			cleanPath:     escMod + "/@latest",
			escapedModule: escMod,
			modulePath:    modPath,
		}, nil
	}

	// Must have .../@v/{leaf}
	if len(segs) >= 3 && segs[len(segs)-2] == "@v" {
		escMod := strings.Join(segs[:len(segs)-2], "/")
		modPath, err := validateAndUnescapeModule(escMod)
		if err != nil {
			return parsedGoPath{}, err
		}
		leaf := segs[len(segs)-1]
		if leaf == "list" {
			return parsedGoPath{
				kind:          routeList,
				cleanPath:     escMod + "/@v/list",
				escapedModule: escMod,
				modulePath:    modPath,
			}, nil
		}

		var kind routeKind
		var ext string
		switch {
		case strings.HasSuffix(leaf, ".info"):
			kind = routeInfo
			ext = ".info"
		case strings.HasSuffix(leaf, ".mod"):
			kind = routeMod
			ext = ".mod"
		case strings.HasSuffix(leaf, ".zip"):
			kind = routeZip
			ext = ".zip"
		default:
			return parsedGoPath{}, domain.InvalidInput(fmt.Sprintf("unsupported go module artifact %q", leaf))
		}

		escVer := strings.TrimSuffix(leaf, ext)
		if escVer == "" {
			return parsedGoPath{}, domain.InvalidInput("empty version in go proxy path")
		}
		ver, err := UnescapePath(escVer)
		if err != nil {
			return parsedGoPath{}, domain.InvalidInput(fmt.Sprintf("invalid case-encoded version %q: %v", escVer, err))
		}
		return parsedGoPath{
			kind:          kind,
			cleanPath:     fmt.Sprintf("%s/@v/%s%s", escMod, escVer, ext),
			escapedModule: escMod,
			modulePath:    modPath,
			escapedVer:    escVer,
			version:       ver,
		}, nil
	}

	return parsedGoPath{}, domain.InvalidInput(fmt.Sprintf("invalid GOPROXY path %q", relPath))
}

func validateAndUnescapeModule(escMod string) (string, error) {
	if escMod == "" {
		return "", domain.InvalidInput("module path cannot be empty")
	}
	for _, seg := range strings.Split(escMod, "/") {
		if seg == "" || seg == "." || seg == ".." || seg == "@v" || seg == "@latest" {
			return "", domain.InvalidInput(fmt.Sprintf("invalid module path segment %q", seg))
		}
		if strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "-") {
			return "", domain.InvalidInput(fmt.Sprintf("invalid leading character in module segment %q", seg))
		}
	}
	modPath, err := UnescapePath(escMod)
	if err != nil {
		return "", err
	}
	return modPath, nil
}

func buildCoord(p parsedGoPath) *spi.Coordinate {
	if p.kind != routeInfo && p.kind != routeMod && p.kind != routeZip {
		return nil
	}
	attrs, _ := json.Marshal(struct {
		Module  string `json:"module"`
		Version string `json:"version"`
		File    string `json:"file"`
	}{
		Module:  p.modulePath,
		Version: p.version,
		File:    path.Base(p.cleanPath),
	})
	return &spi.Coordinate{
		Namespace:         p.modulePath,
		Name:              path.Base(p.modulePath),
		Version:           p.version,
		VariantAttributes: attrs,
	}
}

// ParsePath validates GOPROXY paths (including !x case-encoding) and extracts coordinates for versioned files.
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parsed, err := parseGoRoute(relPath)
	if err != nil {
		return "", nil, err
	}
	return parsed.cleanPath, buildCoord(parsed), nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if contentType == "" {
		contentType = goContentType(cleanPath)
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
	parsed, err := parseGoRoute(req.RelPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	coord := buildCoord(parsed)

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		switch parsed.kind {
		case routeList:
			d.serveList(w, r, req, parsed, rt)
		case routeLatest:
			d.serveLatest(w, r, req, parsed, rt)
		case routeInfo, routeMod, routeZip:
			d.serveVersionFile(w, r, req, parsed.cleanPath, coord, rt)
		case routeSumDB:
			d.serveSumDB(w, r, req, rt, parsed.cleanPath)
		}

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "uploads are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if parsed.kind != routeInfo && parsed.kind != routeMod && parsed.kind != routeZip {
			http.Error(w, "only .info, .mod, and .zip files can be published via PUT", http.StatusMethodNotAllowed)
			return
		}
		var body io.Reader = r.Body
		if parsed.kind == routeInfo {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				http.Error(w, "failed to read .info payload", http.StatusBadRequest)
				return
			}
			var info versionInfo
			if err := json.Unmarshal(raw, &info); err != nil || strings.TrimSpace(info.Version) == "" {
				http.Error(w, "invalid .info JSON payload (must contain Version)", http.StatusBadRequest)
				return
			}
			body = bytes.NewReader(raw)
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = goContentType(parsed.cleanPath)
		}
		asset, err := rt.PutAsset(r.Context(), spi.PutAssetRequest{
			Repository:     req.Repository,
			RelPath:        parsed.cleanPath,
			ContentType:    ct,
			Body:           body,
			Coordinate:     coord,
			ExpectedSHA256: strings.TrimSpace(r.Header.Get("X-Checksum-Sha256")),
		})
		if err != nil {
			writeError(w, err)
			return
		}
		setHeaders(w, asset)
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusCreated)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted || parsed.kind == routeSumDB {
			http.Error(w, "deletes are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if err := rt.DeleteAsset(r.Context(), req.Repository, parsed.cleanPath); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

type versionInfo struct {
	Version string `json:"Version"`
	Time    string `json:"Time,omitempty"`
}

func (d *Driver) serveList(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedGoPath, rt spi.Runtime) {
	ctx := r.Context()

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		// If explicitly stored, serve it directly.
		if _, err := rt.HeadAsset(ctx, req.Repository, parsed.cleanPath); err == nil {
			d.serveLocal(w, r, req.Repository, parsed.cleanPath, rt)
			return
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			writeError(w, err)
			return
		}
		versions, err := d.collectHostedVersions(ctx, req.Repository, parsed.escapedModule, rt)
		if err != nil {
			writeError(w, err)
			return
		}
		if len(versions) == 0 {
			http.Error(w, "go module not found", http.StatusNotFound)
			return
		}
		writeText(w, r, strings.Join(versions, "\n")+"\n")

	case domain.RepoTypeProxy:
		if !d.tryProxy(w, r, req.Repository, parsed.cleanPath, nil, rt) {
			http.Error(w, "go module not found", http.StatusNotFound)
		}

	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		versionSet := make(map[string]struct{})
		for _, m := range members {
			var vers []string
			if age := core.ReleaseWindow(rt, m); m.Type == domain.RepoTypeProxy && age.Minutes != 0 {
				vers, err = matureVersions(ctx, rt, m, parsed.escapedModule, age)
			} else {
				vers, err = d.readMemberVersions(ctx, m, parsed, rt)
			}
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				core.NoStore(w)
				writeError(w, err)
				return
			}
			for _, v := range vers {
				versionSet[v] = struct{}{}
			}
		}
		if len(versionSet) == 0 {
			http.Error(w, "go module not found", http.StatusNotFound)
			return
		}
		versions := make([]string, 0, len(versionSet))
		for v := range versionSet {
			versions = append(versions, v)
		}
		sortVersions(versions)
		writeText(w, r, strings.Join(versions, "\n")+"\n")
	}
}

func (d *Driver) serveLatest(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedGoPath, rt spi.Runtime) {
	ctx := r.Context()

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		if _, err := rt.HeadAsset(ctx, req.Repository, parsed.cleanPath); err == nil {
			d.serveLocal(w, r, req.Repository, parsed.cleanPath, rt)
			return
		} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
			writeError(w, err)
			return
		}
		raw, ok, err := d.synthesizeHostedLatest(ctx, req.Repository, parsed.escapedModule, rt)
		if err != nil {
			writeError(w, err)
			return
		}
		if !ok {
			http.Error(w, "go module not found", http.StatusNotFound)
			return
		}
		writeJSONBytes(w, r, raw)

	case domain.RepoTypeProxy:
		if !d.tryProxy(w, r, req.Repository, parsed.cleanPath, nil, rt) {
			http.Error(w, "go module not found", http.StatusNotFound)
		}

	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		var bestVer string
		var bestRaw []byte
		var withheld bool
		for _, m := range members {
			var raw []byte
			if age := core.ReleaseWindow(rt, m); age.Minutes != 0 {
				raw, err = matureLatest(ctx, rt, m, parsed.escapedModule, age)
				if domain.IsCode(err, domain.ErrCodeQuarantined) {
					withheld = true
					continue
				}
			} else {
				raw, err = d.getMemberLatest(ctx, m, parsed, rt)
			}
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				core.NoStore(w)
				writeError(w, err)
				return
			}
			if len(raw) == 0 {
				continue
			}
			var info versionInfo
			if err := json.Unmarshal(raw, &info); err != nil || info.Version == "" {
				continue
			}
			if bestVer == "" || compareLatestPreference(info.Version, bestVer) > 0 {
				bestVer = info.Version
				bestRaw = raw
			}
		}
		if len(bestRaw) == 0 {
			if withheld {
				core.NoStore(w)
			}
			http.Error(w, "go module not found", http.StatusNotFound)
			return
		}
		writeJSONBytes(w, r, bestRaw)
	}
}

func (d *Driver) serveVersionFile(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, cleanPath, rt)
	case domain.RepoTypeProxy:
		if !d.tryProxy(w, r, req.Repository, cleanPath, coord, rt) {
			http.Error(w, "go module artifact not found", http.StatusNotFound)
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
		http.Error(w, "go module artifact not found", http.StatusNotFound)
	}
}

func (d *Driver) collectHostedVersions(ctx context.Context, repo domain.Repository, escapedModule string, rt spi.Runtime) ([]string, error) {
	prefix := escapedModule + "/@v/"
	set := make(map[string]struct{})
	if err := walkVisibleAssets(ctx, rt, repo, prefix, func(a domain.Asset) error {
		if v, ok := extractVersionFromAssetPath(prefix, a.Path); ok {
			set[v] = struct{}{}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	versions := make([]string, 0, len(set))
	for v := range set {
		versions = append(versions, v)
	}
	sortVersions(versions)
	return versions, nil
}

func (d *Driver) readMemberVersions(ctx context.Context, repo domain.Repository, parsed parsedGoPath, rt spi.Runtime) ([]string, error) {
	var raw []byte
	var err error
	switch repo.Type {
	case domain.RepoTypeHosted:
		raw, err = readStoredMetadata(ctx, rt, repo, parsed.cleanPath)
	case domain.RepoTypeProxy:
		raw, err = d.getOrFetchProxyBytes(ctx, repo, parsed.cleanPath, rt)
	default:
		return nil, domain.NotFound("go repository member not found")
	}
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	cached, err := d.collectHostedVersions(ctx, repo, parsed.escapedModule, rt)
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return nil, err
	}
	set := make(map[string]struct{})
	for _, line := range strings.Split(string(raw), "\n") {
		if v := strings.TrimSpace(line); v != "" {
			set[v] = struct{}{}
		}
	}
	for _, v := range cached {
		set[v] = struct{}{}
	}
	versions := make([]string, 0, len(set))
	for v := range set {
		versions = append(versions, v)
	}
	return versions, nil
}

func readStoredMetadata(ctx context.Context, rt spi.Runtime, repo domain.Repository, p string) ([]byte, error) {
	_, rc, err := rt.GetAsset(ctx, repo, p)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 4<<20))
}

func (d *Driver) synthesizeHostedLatest(ctx context.Context, repo domain.Repository, escapedModule string, rt spi.Runtime) ([]byte, bool, error) {
	prefix := escapedModule + "/@v/"
	var best string
	var ts time.Time
	if err := walkVisibleAssets(ctx, rt, repo, prefix, func(a domain.Asset) error {
		if v, ok := extractVersionFromAssetPath(prefix, a.Path); ok {
			switch {
			case best == "" || compareLatestPreference(v, best) > 0:
				best, ts = v, a.CreatedAt
			case v == best && a.CreatedAt.After(ts):
				ts = a.CreatedAt
			}
		}
		return nil
	}); err != nil {
		return nil, false, err
	}
	if best == "" {
		return nil, false, nil
	}

	// Prefer stored .info JSON for the newest version.
	infoPath := fmt.Sprintf("%s/@v/%s.info", escapedModule, EscapePath(best))
	info, err := readStoredMetadata(ctx, rt, repo, infoPath)
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) && !domain.IsCode(err, domain.ErrCodeForbidden) {
		return nil, false, err
	}
	if len(info) > 0 {
		return info, true, nil
	}

	// Synthesize .info JSON from asset timestamp if only .mod/.zip exist.
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	raw, _ := json.Marshal(versionInfo{
		Version: best,
		Time:    ts.UTC().Format(time.RFC3339),
	})
	return raw, true, nil
}

func (d *Driver) getMemberLatest(ctx context.Context, repo domain.Repository, parsed parsedGoPath, rt spi.Runtime) ([]byte, error) {
	switch repo.Type {
	case domain.RepoTypeHosted:
		raw, err := readStoredMetadata(ctx, rt, repo, parsed.cleanPath)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
		if len(raw) > 0 {
			return raw, nil
		}
		raw, _, err = d.synthesizeHostedLatest(ctx, repo, parsed.escapedModule, rt)
		return raw, err
	case domain.RepoTypeProxy:
		return d.getOrFetchProxyBytes(ctx, repo, parsed.cleanPath, rt)
	default:
		return nil, domain.NotFound("go repository member not found")
	}
}

func (d *Driver) getOrFetchProxyBytes(ctx context.Context, repo domain.Repository, cleanPath string, rt spi.Runtime) ([]byte, error) {
	return spi.ReadProxyAsset(ctx, rt, repo, cleanPath, spi.ProxyCacheOptions{
		Mutable: true, ContentType: goContentType(cleanPath), MaxBytes: 8 << 20,
	})
}

func (d *Driver) tryProxy(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
	if age := core.ReleaseWindow(rt, repo); age.Minutes != 0 {
		p, err := parseGoRoute(cleanPath)
		if err != nil {
			writeError(w, err)
			return true
		}
		if serveGatedProxy(w, r, repo, p, rt, age) {
			return true
		}
	}
	_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, cleanPath, spi.ProxyCacheOptions{
		Coordinate:  coord,
		ContentType: goContentType(cleanPath),
	})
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
	endpoint := fmt.Sprintf("%s/repository/%s", strings.TrimRight(baseURL, "/"), repo.Name)
	snippets := []spi.ClientSnippet{
		{
			Title:       "Configure GOPROXY (Environment Variable)",
			Language:    "bash",
			Description: "Point Go toolchain module resolution at this Arka Go module proxy.",
			Content: fmt.Sprintf(`export GOPROXY=%s,direct
go env -w GOPROXY=%s,direct`, endpoint, endpoint),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Publish Go Module Artifacts (curl)",
			Language:    "bash",
			Description: "Upload .info, .mod, and .zip files for a versioned module.",
			Content: fmt.Sprintf(`curl -fS -u <user>:<token> --upload-file v1.0.0.info %s/github.com/acme/demo/@v/v1.0.0.info
curl -fS -u <user>:<token> --upload-file v1.0.0.mod  %s/github.com/acme/demo/@v/v1.0.0.mod
curl -fS -u <user>:<token> --upload-file v1.0.0.zip  %s/github.com/acme/demo/@v/v1.0.0.zip`, endpoint, endpoint, endpoint),
		})
	}
	return snippets
}

// --- Helpers ---

func extractVersionFromAssetPath(prefix, assetPath string) (string, bool) {
	if !strings.HasPrefix(assetPath, prefix) {
		return "", false
	}
	leaf := strings.TrimPrefix(assetPath, prefix)
	if strings.Contains(leaf, "/") {
		return "", false
	}
	for _, ext := range []string{".info", ".mod", ".zip"} {
		if strings.HasSuffix(leaf, ext) {
			escVer := strings.TrimSuffix(leaf, ext)
			if escVer == "" {
				return "", false
			}
			ver, err := UnescapePath(escVer)
			if err != nil {
				return "", false
			}
			return ver, true
		}
	}
	return "", false
}

type parsedSemver struct {
	valid      bool
	major      int
	minor      int
	patch      int
	prerelease string
}

func parseSemver(v string) parsedSemver {
	if !strings.HasPrefix(v, "v") {
		return parsedSemver{}
	}
	s := v[1:]
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return parsedSemver{}
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return parsedSemver{}
	}
	var min, pat int
	if len(parts) >= 2 {
		min, err = strconv.Atoi(parts[1])
		if err != nil {
			return parsedSemver{}
		}
	}
	if len(parts) == 3 {
		pat, err = strconv.Atoi(parts[2])
		if err != nil {
			return parsedSemver{}
		}
	}
	return parsedSemver{valid: true, major: maj, minor: min, patch: pat, prerelease: pre}
}

func compareSemver(a, b string) int {
	pa, pb := parseSemver(a), parseSemver(b)
	if !pa.valid && !pb.valid {
		return strings.Compare(a, b)
	}
	if !pa.valid {
		return -1
	}
	if !pb.valid {
		return 1
	}
	if pa.major != pb.major {
		return cmpInt(pa.major, pb.major)
	}
	if pa.minor != pb.minor {
		return cmpInt(pa.minor, pb.minor)
	}
	if pa.patch != pb.patch {
		return cmpInt(pa.patch, pb.patch)
	}
	if pa.prerelease == pb.prerelease {
		return strings.Compare(a, b)
	}
	if pa.prerelease == "" {
		return 1
	}
	if pb.prerelease == "" {
		return -1
	}
	return comparePrerelease(pa.prerelease, pb.prerelease)
}

// compareLatestPreference ranks stable releases above prereleases (per Go module @latest rules).
func compareLatestPreference(a, b string) int {
	pa, pb := parseSemver(a), parseSemver(b)
	aStable := pa.valid && pa.prerelease == ""
	bStable := pb.valid && pb.prerelease == ""
	if aStable != bStable {
		if aStable {
			return 1
		}
		return -1
	}
	return compareSemver(a, b)
}

func comparePrerelease(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		if as[i] == bs[i] {
			continue
		}
		ai, aErr := strconv.Atoi(as[i])
		bi, bErr := strconv.Atoi(bs[i])
		switch {
		case aErr == nil && bErr == nil:
			return cmpInt(ai, bi)
		case aErr == nil:
			return -1
		case bErr == nil:
			return 1
		default:
			return strings.Compare(as[i], bs[i])
		}
	}
	return cmpInt(len(as), len(bs))
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func sortVersions(versions []string) {
	sort.Slice(versions, func(i, j int) bool {
		return compareSemver(versions[i], versions[j]) < 0
	})
}

func goContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".info"), strings.HasSuffix(p, "/@latest"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(p, ".mod"), strings.HasSuffix(p, "/@v/list"):
		return "text/plain; charset=utf-8"
	case strings.HasSuffix(p, ".zip"):
		return "application/zip"
	default:
		return "application/octet-stream"
	}
}

func writeText(w http.ResponseWriter, r *http.Request, body string) {
	b := []byte(body)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

func writeJSONBytes(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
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

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{FileAttributes: true, Classify: spi.Archives(spi.Metadata, ".zip")}
}
