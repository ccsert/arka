package cargo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var crateNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// Driver implements spi.FormatDriver for Cargo Sparse Registries (RFC 2789, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func (*Driver) AllowsOverwrite(key string) bool { return strings.HasPrefix(key, "index/") }

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "cargo",
		DisplayName: "Cargo (Rust)",
		Description: "Cargo Sparse Registry (RFC 2789) with binary publish frames, sparse index JSONL management, yank/unyank, Hosted, Proxy, Group, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true, HostedDirectoryDelete: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

// SparseIndexPath computes the RFC 2789 lowercased sparse index path for a crate name:
// 1/{n}, 2/{n}, 3/{c}/{n}, or {ab}/{cd}/{n}.
func SparseIndexPath(name string) (string, error) {
	if !isValidCrateName(name) {
		return "", domain.InvalidInput(fmt.Sprintf("invalid cargo crate name %q", name))
	}
	lower := strings.ToLower(name)
	switch len(lower) {
	case 1:
		return "1/" + lower, nil
	case 2:
		return "2/" + lower, nil
	case 3:
		return fmt.Sprintf("3/%s/%s", lower[:1], lower), nil
	default:
		return fmt.Sprintf("%s/%s/%s", lower[:2], lower[2:4], lower), nil
	}
}

type routeKind int

const (
	routeInvalid routeKind = iota
	routeConfig
	routePublish
	routeDownload
	routeYank
	routeUnyank
	routeSparseIndex
	routeStoredCrate
	routeStoredIndex
)

type parsedCargoRoute struct {
	kind       routeKind
	cleanPath  string
	crateName  string
	version    string
	sparsePath string
}

func parseCargoRoute(relPath string) (parsedCargoRoute, error) {
	trimmed := strings.TrimSpace(relPath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return parsedCargoRoute{}, domain.InvalidInput("cargo path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return parsedCargoRoute{}, domain.InvalidInput("backslashes are not allowed in cargo path")
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return parsedCargoRoute{}, domain.InvalidInput("invalid path segment in cargo path")
		}
	}

	// config.json
	if trimmed == "config.json" {
		return parsedCargoRoute{kind: routeConfig, cleanPath: "config.json"}, nil
	}

	// api/v1/crates/...
	if len(segs) >= 4 && segs[0] == "api" && segs[1] == "v1" && segs[2] == "crates" {
		if len(segs) == 4 && segs[3] == "new" {
			return parsedCargoRoute{kind: routePublish, cleanPath: "api/v1/crates/new"}, nil
		}
		if len(segs) == 6 {
			name, vers, action := segs[3], segs[4], segs[5]
			if !isValidCrateName(name) || !isValidVersion(vers) {
				return parsedCargoRoute{}, domain.InvalidInput("invalid crate name or version")
			}
			sp, _ := SparseIndexPath(name)
			switch action {
			case "download":
				return parsedCargoRoute{
					kind:       routeDownload,
					cleanPath:  fmt.Sprintf("crates/%s/%s/%s-%s.crate", name, vers, name, vers),
					crateName:  name,
					version:    vers,
					sparsePath: sp,
				}, nil
			case "yank":
				return parsedCargoRoute{
					kind:       routeYank,
					cleanPath:  trimmed,
					crateName:  name,
					version:    vers,
					sparsePath: sp,
				}, nil
			case "unyank":
				return parsedCargoRoute{
					kind:       routeUnyank,
					cleanPath:  trimmed,
					crateName:  name,
					version:    vers,
					sparsePath: sp,
				}, nil
			}
		}
		return parsedCargoRoute{}, domain.InvalidInput(fmt.Sprintf("invalid cargo API path %q", relPath))
	}

	// Stored crate path: crates/{name}/{vers}/{file}.crate
	if len(segs) == 4 && segs[0] == "crates" {
		name, vers, file := segs[1], segs[2], segs[3]
		if !isValidCrateName(name) || !isValidVersion(vers) || !strings.HasSuffix(file, ".crate") {
			return parsedCargoRoute{}, domain.InvalidInput(fmt.Sprintf("invalid stored crate path %q", relPath))
		}
		sp, _ := SparseIndexPath(name)
		return parsedCargoRoute{
			kind:       routeStoredCrate,
			cleanPath:  fmt.Sprintf("crates/%s/%s/%s", name, vers, file),
			crateName:  name,
			version:    vers,
			sparsePath: sp,
		}, nil
	}

	// Stored index path: index/{sparsePath}
	if len(segs) >= 3 && segs[0] == "index" {
		sub := strings.Join(segs[1:], "/")
		if name, sp, ok := matchSparsePath(segs[1:]); ok {
			return parsedCargoRoute{
				kind:       routeStoredIndex,
				cleanPath:  "index/" + sp,
				crateName:  name,
				sparsePath: sp,
			}, nil
		}
		return parsedCargoRoute{}, domain.InvalidInput(fmt.Sprintf("invalid stored sparse index path %q", sub))
	}

	// Public RFC 2789 sparse index path: 1/{n}, 2/{n}, 3/{c}/{n}, {ab}/{cd}/{n}
	if name, sp, ok := matchSparsePath(segs); ok {
		return parsedCargoRoute{
			kind:       routeSparseIndex,
			cleanPath:  sp,
			crateName:  name,
			sparsePath: sp,
		}, nil
	}

	return parsedCargoRoute{}, domain.InvalidInput(fmt.Sprintf("invalid cargo path %q", relPath))
}

func matchSparsePath(segs []string) (crateName string, canonicalSparse string, ok bool) {
	switch len(segs) {
	case 2:
		prefix, name := segs[0], segs[1]
		if (prefix == "1" && len(name) == 1) || (prefix == "2" && len(name) == 2) {
			if sp, err := SparseIndexPath(name); err == nil && sp == strings.ToLower(prefix+"/"+name) {
				return strings.ToLower(name), sp, true
			}
		}
	case 3:
		p1, p2, name := segs[0], segs[1], segs[2]
		if p1 == "3" && len(p2) == 1 && len(name) == 3 {
			if sp, err := SparseIndexPath(name); err == nil && sp == strings.ToLower(fmt.Sprintf("3/%s/%s", p2, name)) {
				return strings.ToLower(name), sp, true
			}
		}
		if len(p1) == 2 && len(p2) == 2 && len(name) >= 4 {
			if sp, err := SparseIndexPath(name); err == nil && sp == strings.ToLower(fmt.Sprintf("%s/%s/%s", p1, p2, name)) {
				return strings.ToLower(name), sp, true
			}
		}
	}
	return "", "", false
}

func buildCoord(name, vers, description, license string) *spi.Coordinate {
	attrs, _ := json.Marshal(struct {
		Name        string `json:"name"`
		Version     string `json:"version"`
		Description string `json:"description,omitempty"`
		License     string `json:"license,omitempty"`
	}{
		Name:        name,
		Version:     vers,
		Description: description,
		License:     license,
	})
	return &spi.Coordinate{
		Name:       name,
		Version:    vers,
		Attributes: attrs,
	}
}

// ParsePath validates Cargo registry/storage paths and extracts coordinates for crate tarballs.
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parsed, err := parseCargoRoute(relPath)
	if err != nil {
		return "", nil, err
	}
	if parsed.kind == routeStoredCrate || parsed.kind == routeDownload {
		return parsed.cleanPath, buildCoord(parsed.crateName, parsed.version, "", ""), nil
	}
	return parsed.cleanPath, nil, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	plan, err := d.PlanMigrationAsset(spi.RemoteAsset{Path: relPath})
	if err != nil {
		return domain.Asset{}, err
	}
	if plan.SkipGenerated {
		return domain.Asset{}, domain.InvalidInput("cannot import generated Cargo metadata")
	}
	cleanPath, coord, err := d.ParsePath(plan.TargetPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if contentType == "" {
		contentType = cargoContentType(cleanPath)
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
	parsed, err := parseCargoRoute(req.RelPath)
	if err != nil {
		writeCargoError(w, http.StatusBadRequest, err.Error())
		return
	}

	switch parsed.kind {
	case routeConfig:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeCargoError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveConfig(w, r, req)

	case routePublish:
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", "PUT")
			writeCargoError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if req.Repository.Type != domain.RepoTypeHosted {
			writeCargoError(w, http.StatusMethodNotAllowed, "cargo publish is only supported on hosted repositories")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		d.servePublish(w, r, req.Repository, rt)

	case routeDownload, routeStoredCrate:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeCargoError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveCrateDownload(w, r, req, parsed, rt)

	case routeSparseIndex, routeStoredIndex:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeCargoError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveSparseIndex(w, r, req, parsed.sparsePath, rt)

	case routeYank:
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			writeCargoError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if req.Repository.Type != domain.RepoTypeHosted {
			writeCargoError(w, http.StatusMethodNotAllowed, "yank is only supported on hosted repositories")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		d.serveYankToggle(w, r, req.Repository, parsed, true, rt)

	case routeUnyank:
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", "PUT")
			writeCargoError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if req.Repository.Type != domain.RepoTypeHosted {
			writeCargoError(w, http.StatusMethodNotAllowed, "unyank is only supported on hosted repositories")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		d.serveYankToggle(w, r, req.Repository, parsed, false, rt)

	default:
		writeCargoError(w, http.StatusNotFound, "cargo resource not found")
	}
}

func (d *Driver) serveConfig(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest) {
	base := strings.TrimRight(req.BaseURL, "/")
	repoBase := fmt.Sprintf("%s/repository/%s", base, req.Repository.Name)
	cfg := struct {
		DL  string `json:"dl"`
		API string `json:"api"`
	}{
		DL:  repoBase + "/api/v1/crates",
		API: repoBase,
	}
	raw, _ := json.Marshal(cfg)
	writeJSONBytes(w, r, http.StatusOK, raw)
}

func (d *Driver) serveCrateDownload(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedCargoRoute, rt spi.Runtime) {
	ctx := r.Context()
	storedPath := parsed.cleanPath
	upstreamPath := fmt.Sprintf("api/v1/crates/%s/%s/download", parsed.crateName, parsed.version)
	coord := buildCoord(parsed.crateName, parsed.version, "", "")

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, storedPath, rt)
	case domain.RepoTypeProxy:
		if !d.tryProxyCrate(w, r, req.Repository, storedPath, upstreamPath, coord, rt) {
			writeCargoError(w, http.StatusNotFound, "crate archive not found")
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted {
				if _, err := rt.HeadAsset(ctx, m, storedPath); err == nil {
					d.serveLocal(w, r, m, storedPath, rt)
					return
				}
			} else if m.Type == domain.RepoTypeProxy {
				if d.tryProxyCrate(w, r, m, storedPath, upstreamPath, coord, rt) {
					return
				}
			}
		}
		writeCargoError(w, http.StatusNotFound, "crate archive not found")
	}
}

func (d *Driver) serveSparseIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, sparsePath string, rt spi.Runtime) {
	ctx := r.Context()
	indexAssetPath := "index/" + sparsePath

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, indexAssetPath, rt)

	case domain.RepoTypeProxy:
		if !d.tryProxyIndex(w, r, req.Repository, indexAssetPath, sparsePath, rt) {
			http.Error(w, "crate index not found", http.StatusNotFound)
		}

	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		seenVers := make(map[string]struct{})
		var merged []indexEntry
		for _, m := range members {
			var entries []indexEntry
			switch m.Type {
			case domain.RepoTypeHosted:
				entries, err = d.readLocalIndexEntries(ctx, m, indexAssetPath, rt)
			case domain.RepoTypeProxy:
				entries, err = d.readOrFetchProxyIndexEntries(ctx, m, indexAssetPath, sparsePath, rt)
			}
			if domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden) {
				continue
			}
			if err != nil {
				writeError(w, err)
				return
			}
			for _, e := range entries {
				if _, exists := seenVers[e.Vers]; !exists {
					seenVers[e.Vers] = struct{}{}
					merged = append(merged, e)
				}
			}
		}
		if len(merged) == 0 {
			http.Error(w, "crate index not found", http.StatusNotFound)
			return
		}
		raw, err := marshalIndexEntries(merged)
		if err != nil {
			http.Error(w, "failed to marshal sparse index", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
	}
}

func (d *Driver) tryProxyCrate(w http.ResponseWriter, r *http.Request, repo domain.Repository, storedPath, upstreamPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
	_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, storedPath, spi.ProxyCacheOptions{
		Coordinate:    coord,
		ContentType:   "application/gzip",
		UpstreamPaths: []string{upstreamPath, storedPath},
	})
	if err != nil || !found {
		return false
	}
	d.serveLocal(w, r, repo, storedPath, rt)
	return true
}

func (d *Driver) tryProxyIndex(w http.ResponseWriter, r *http.Request, repo domain.Repository, indexAssetPath, sparsePath string, rt spi.Runtime) bool {
	_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, indexAssetPath, sparseIndexProxyOptions(sparsePath))
	if err != nil || !found {
		return false
	}
	return spi.ServeAsset(w, r, rt, repo, indexAssetPath, spi.ServeAssetOptions{
		ContentTypeOverride: "text/plain; charset=utf-8",
	}) == nil
}

func (d *Driver) readOrFetchProxyIndexEntries(ctx context.Context, repo domain.Repository, indexAssetPath, sparsePath string, rt spi.Runtime) ([]indexEntry, error) {
	raw, err := spi.ReadProxyAsset(ctx, rt, repo, indexAssetPath, sparseIndexProxyOptions(sparsePath))
	if err != nil {
		return nil, err
	}
	return parseIndexEntries(raw, path.Base(indexAssetPath))
}

func sparseIndexProxyOptions(sparsePath string) spi.ProxyCacheOptions {
	return spi.ProxyCacheOptions{
		Mutable: true, UpstreamPaths: []string{sparsePath}, ContentType: "text/plain; charset=utf-8", MaxBytes: maxSparseIndexBytes,
	}
}

func (d *Driver) serveLocal(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, rt spi.Runtime) {
	if err := spi.ServeAsset(w, r, rt, repo, cleanPath, spi.ServeAssetOptions{
		AllowPresignRedirect: strings.HasSuffix(cleanPath, ".crate") && !strings.HasPrefix(cleanPath, "index/"),
	}); err != nil {
		writeError(w, err)
	}
}

func (d *Driver) ClientSnippets(baseURL string, repo domain.Repository) []spi.ClientSnippet {
	endpoint := fmt.Sprintf("%s/repository/%s/", strings.TrimRight(baseURL, "/"), repo.Name)
	snippets := []spi.ClientSnippet{
		{
			Title:       ".cargo/config.toml (Sparse Registry)",
			Language:    "toml",
			Description: "Configure Cargo to resolve crates from this Arka sparse registry (RFC 2789).",
			Content: fmt.Sprintf(`[registries.arka]
index = "sparse+%s"`, endpoint),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Publish Crate with cargo publish",
			Language:    "bash",
			Description: "Authenticate with an Arka API token and publish the crate.",
			Content:     "cargo publish --registry arka --token <YOUR_ARKA_API_TOKEN>",
		})
	}
	return snippets
}

// --- Helpers ---

func isValidCrateName(name string) bool {
	return name != "" && len(name) <= 64 && crateNameRe.MatchString(name)
}

func isValidVersion(vers string) bool {
	if vers == "" || vers == "." || vers == ".." {
		return false
	}
	return !strings.ContainsAny(vers, "/\\ \t\r\n")
}

func cargoContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".crate"):
		return "application/gzip"
	case strings.HasSuffix(p, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasPrefix(p, "index/") || path.Ext(p) == "":
		return "text/plain; charset=utf-8"
	default:
		return "application/octet-stream"
	}
}

func writeJSONBytes(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func writeCargoError(w http.ResponseWriter, status int, detail string) {
	payload, _ := json.Marshal(struct {
		Errors []struct {
			Detail string `json:"detail"`
		} `json:"errors"`
	}{
		Errors: []struct {
			Detail string `json:"detail"`
		}{{Detail: detail}},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func writeError(w http.ResponseWriter, err error) {
	if spi.WritePolicyProblem(w, err) {
		return
	}
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
		}
		writeCargoError(w, de.Status, de.Message)
		return
	}
	writeCargoError(w, http.StatusInternalServerError, "internal server error")
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Index, ".crate", "/download")}
}
