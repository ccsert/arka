package conan

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const conanCapabilitiesHeader = "revisions"

// Driver implements spi.FormatDriver for Conan v2 (C/C++) registries (Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "conan",
		DisplayName: "Conan v2 (C/C++)",
		Description: "Conan v2 C/C++ package registry with recipe/package revisions, file upload/download, search, authentication, Hosted, Proxy, Group, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

type routeKind int

const (
	routeInvalid routeKind = iota
	routePing
	routeAuth
	routeSearch
	routeRecipeRevisions
	routeRecipeLatest
	routeRecipeFilesList
	routeRecipeFile
	routePackageRevisions
	routePackageLatest
	routePackageFilesList
	routePackageFile
)

type parsedConanRoute struct {
	kind         routeKind
	cleanPath    string // Stored path for file routes (conans/...) or normalized route path
	upstreamPath string // Conan v2 API path (v2/...)
	name         string
	version      string
	user         string
	channel      string
	rrev         string
	pkgID        string
	prev         string
	filePath     string
}

func (p parsedConanRoute) recipeRef() string {
	return fmt.Sprintf("%s/%s@%s/%s", p.name, p.version, p.user, p.channel)
}

func (p parsedConanRoute) packageRef() string {
	return fmt.Sprintf("%s/%s@%s/%s#%s:%s", p.name, p.version, p.user, p.channel, p.rrev, p.pkgID)
}

func parseConanRoute(relPath string) (parsedConanRoute, error) {
	trimmed := strings.TrimSpace(relPath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return parsedConanRoute{}, domain.InvalidInput("conan path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return parsedConanRoute{}, domain.InvalidInput("backslashes are not allowed in conan path")
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return parsedConanRoute{}, domain.InvalidInput("invalid path segment in conan path")
		}
	}

	// v1/ping and v2/ping
	if len(segs) == 2 && (segs[0] == "v1" || segs[0] == "v2") && segs[1] == "ping" {
		return parsedConanRoute{kind: routePing, cleanPath: trimmed, upstreamPath: trimmed}, nil
	}

	// v2/users/authenticate and v2/users/check_credentials
	if len(segs) == 3 && segs[0] == "v2" && segs[1] == "users" && (segs[2] == "authenticate" || segs[2] == "check_credentials") {
		return parsedConanRoute{kind: routeAuth, cleanPath: trimmed, upstreamPath: trimmed}, nil
	}

	// v2/conans/search
	if len(segs) == 3 && segs[0] == "v2" && segs[1] == "conans" && segs[2] == "search" {
		return parsedConanRoute{kind: routeSearch, cleanPath: "v2/conans/search", upstreamPath: "v2/conans/search"}, nil
	}

	// Normalize either "v2/conans/..." or stored "conans/..."
	var tail []string
	if len(segs) >= 2 && segs[0] == "v2" && segs[1] == "conans" {
		tail = segs[2:]
	} else if len(segs) >= 1 && segs[0] == "conans" {
		tail = segs[1:]
	} else {
		return parsedConanRoute{}, domain.InvalidInput(fmt.Sprintf("unsupported conan path %q", relPath))
	}

	// All conans routes start with {name}/{version}/{user}/{channel}/...
	if len(tail) < 5 {
		return parsedConanRoute{}, domain.InvalidInput(fmt.Sprintf("incomplete conan recipe path %q", relPath))
	}
	name, version, user, channel := tail[0], tail[1], tail[2], tail[3]
	if !isValidConanSeg(name) || !isValidConanSeg(version) || !isValidConanSeg(user) || !isValidConanSeg(channel) {
		return parsedConanRoute{}, domain.InvalidInput("invalid conan reference coordinates")
	}

	base := parsedConanRoute{
		name:    name,
		version: version,
		user:    user,
		channel: channel,
	}
	recipeBase := fmt.Sprintf("conans/%s/%s/%s/%s", name, version, user, channel)
	rest := tail[4:]

	// .../revisions
	if len(rest) == 1 && rest[0] == "revisions" {
		base.kind = routeRecipeRevisions
		base.cleanPath = recipeBase + "/revisions"
		base.upstreamPath = "v2/" + base.cleanPath
		return base, nil
	}

	// .../latest
	if len(rest) == 1 && rest[0] == "latest" {
		base.kind = routeRecipeLatest
		base.cleanPath = recipeBase + "/latest"
		base.upstreamPath = "v2/" + base.cleanPath
		return base, nil
	}

	// .../revisions/{rrev}/...
	if len(rest) >= 3 && rest[0] == "revisions" {
		rrev := rest[1]
		if !isValidConanSeg(rrev) {
			return parsedConanRoute{}, domain.InvalidInput("invalid recipe revision")
		}
		base.rrev = rrev
		rrevBase := fmt.Sprintf("%s/revisions/%s", recipeBase, rrev)

		// .../revisions/{rrev}/files
		if len(rest) == 3 && rest[2] == "files" {
			base.kind = routeRecipeFilesList
			base.cleanPath = rrevBase + "/files"
			base.upstreamPath = "v2/" + base.cleanPath
			return base, nil
		}

		// .../revisions/{rrev}/files/{file...}
		if len(rest) >= 4 && rest[2] == "files" {
			fileRel := strings.Join(rest[3:], "/")
			base.kind = routeRecipeFile
			base.filePath = fileRel
			base.cleanPath = rrevBase + "/files/" + fileRel
			base.upstreamPath = "v2/" + base.cleanPath
			return base, nil
		}

		// .../revisions/{rrev}/packages/{pkgid}/...
		if len(rest) >= 5 && rest[2] == "packages" {
			pkgID := rest[3]
			if !isValidConanSeg(pkgID) {
				return parsedConanRoute{}, domain.InvalidInput("invalid package id")
			}
			base.pkgID = pkgID
			pkgBase := fmt.Sprintf("%s/packages/%s", rrevBase, pkgID)
			pkgRest := rest[4:]

			if len(pkgRest) == 1 && pkgRest[0] == "revisions" {
				base.kind = routePackageRevisions
				base.cleanPath = pkgBase + "/revisions"
				base.upstreamPath = "v2/" + base.cleanPath
				return base, nil
			}
			if len(pkgRest) == 1 && pkgRest[0] == "latest" {
				base.kind = routePackageLatest
				base.cleanPath = pkgBase + "/latest"
				base.upstreamPath = "v2/" + base.cleanPath
				return base, nil
			}
			if len(pkgRest) >= 3 && pkgRest[0] == "revisions" {
				prev := pkgRest[1]
				if !isValidConanSeg(prev) {
					return parsedConanRoute{}, domain.InvalidInput("invalid package revision")
				}
				base.prev = prev
				prevBase := fmt.Sprintf("%s/revisions/%s", pkgBase, prev)

				if len(pkgRest) == 3 && pkgRest[2] == "files" {
					base.kind = routePackageFilesList
					base.cleanPath = prevBase + "/files"
					base.upstreamPath = "v2/" + base.cleanPath
					return base, nil
				}
				if len(pkgRest) >= 4 && pkgRest[2] == "files" {
					fileRel := strings.Join(pkgRest[3:], "/")
					base.kind = routePackageFile
					base.filePath = fileRel
					base.cleanPath = prevBase + "/files/" + fileRel
					base.upstreamPath = "v2/" + base.cleanPath
					return base, nil
				}
			}
		}
	}

	return parsedConanRoute{}, domain.InvalidInput(fmt.Sprintf("invalid conan v2 path %q", relPath))
}

func buildCoord(p parsedConanRoute) *spi.Coordinate {
	if p.kind != routeRecipeFile && p.kind != routePackageFile {
		return nil
	}
	attrs, _ := json.Marshal(struct {
		User     string `json:"user"`
		Channel  string `json:"channel"`
		RRev     string `json:"rrev"`
		PkgID    string `json:"pkgId,omitempty"`
		PRev     string `json:"prev,omitempty"`
		FilePath string `json:"filePath"`
	}{
		User:     p.user,
		Channel:  p.channel,
		RRev:     p.rrev,
		PkgID:    p.pkgID,
		PRev:     p.prev,
		FilePath: p.filePath,
	})
	return &spi.Coordinate{
		Namespace:  p.user + "/" + p.channel,
		Name:       p.name,
		Version:    p.version,
		Attributes: attrs,
	}
}

// ParsePath validates Conan v2 REST/storage paths and extracts coordinates for recipe & package files.
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parsed, err := parseConanRoute(relPath)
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
		contentType = conanContentType(cleanPath)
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
	w.Header().Set("X-Conan-Server-Capabilities", conanCapabilitiesHeader)

	parsed, err := parseConanRoute(req.RelPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch parsed.kind {
	case routePing:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusOK)

	case routeAuth:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !req.Principal.Authenticated {
			w.Header().Set("WWW-Authenticate", `Basic realm="Arka"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		body := []byte(req.Principal.Username)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(body)
		}

	case routeSearch:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveSearch(w, r, req, rt)

	case routeRecipeRevisions:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveRevisions(w, r, req, parsed, false, rt)

	case routeRecipeLatest:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveLatest(w, r, req, parsed, false, rt)

	case routeRecipeFilesList:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveFilesList(w, r, req, parsed, rt)

	case routePackageRevisions:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveRevisions(w, r, req, parsed, true, rt)

	case routePackageLatest:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveLatest(w, r, req, parsed, true, rt)

	case routePackageFilesList:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveFilesList(w, r, req, parsed, rt)

	case routeRecipeFile, routePackageFile:
		d.serveFileEndpoint(w, r, req, parsed, rt)
	}
}

type revisionItem struct {
	Revision string `json:"revision"`
	Time     string `json:"time"`
}

type revisionsResponse struct {
	Reference string         `json:"reference"`
	Revisions []revisionItem `json:"revisions"`
}

type filesListResponse struct {
	Files map[string]struct{} `json:"files"`
}

type searchResponse struct {
	Results []string `json:"results"`
}

func (d *Driver) serveFileEndpoint(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedConanRoute, rt spi.Runtime) {
	ctx := r.Context()
	coord := buildCoord(parsed)

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		switch req.Repository.Type {
		case domain.RepoTypeHosted:
			d.serveLocal(w, r, req.Repository, parsed.cleanPath, rt)
		case domain.RepoTypeProxy:
			if !d.tryProxyFile(w, r, req.Repository, parsed.cleanPath, parsed.upstreamPath, coord, rt) {
				http.Error(w, "conan file not found", http.StatusNotFound)
			}
		case domain.RepoTypeGroup:
			members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
			if err != nil {
				writeError(w, err)
				return
			}
			for _, m := range members {
				if m.Type == domain.RepoTypeHosted {
					if _, err := rt.HeadAsset(ctx, m, parsed.cleanPath); err == nil {
						d.serveLocal(w, r, m, parsed.cleanPath, rt)
						return
					}
				} else if m.Type == domain.RepoTypeProxy {
					if d.tryProxyFile(w, r, m, parsed.cleanPath, parsed.upstreamPath, coord, rt) {
						return
					}
				}
			}
			http.Error(w, "conan file not found", http.StatusNotFound)
		}

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "uploads are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		ct := r.Header.Get("Content-Type")
		if ct == "" {
			ct = conanContentType(parsed.cleanPath)
		}
		asset, err := rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:     req.Repository,
			RelPath:        parsed.cleanPath,
			ContentType:    ct,
			Body:           r.Body,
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
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "deletes are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		if err := rt.DeleteAsset(ctx, req.Repository, parsed.cleanPath); err != nil {
			writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Driver) serveRevisions(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedConanRoute, isPackage bool, rt spi.Runtime) {
	revs, err := d.collectRevisions(r.Context(), req, parsed, isPackage, rt)
	if err != nil {
		writeError(w, err)
		return
	}
	if len(revs) == 0 {
		http.Error(w, "revisions not found", http.StatusNotFound)
		return
	}
	ref := parsed.recipeRef()
	if isPackage {
		ref = parsed.packageRef()
	}
	raw, _ := json.Marshal(revisionsResponse{
		Reference: ref,
		Revisions: revs,
	})
	writeJSON(w, r, raw)
}

func (d *Driver) serveLatest(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedConanRoute, isPackage bool, rt spi.Runtime) {
	revs, err := d.collectRevisions(r.Context(), req, parsed, isPackage, rt)
	if err != nil {
		writeError(w, err)
		return
	}
	if len(revs) == 0 {
		http.Error(w, "latest revision not found", http.StatusNotFound)
		return
	}
	raw, _ := json.Marshal(revs[0])
	writeJSON(w, r, raw)
}

func (d *Driver) collectRevisions(ctx context.Context, req spi.ProtocolRequest, parsed parsedConanRoute, isPackage bool, rt spi.Runtime) ([]revisionItem, error) {
	prefix := fmt.Sprintf("conans/%s/%s/%s/%s/revisions/", parsed.name, parsed.version, parsed.user, parsed.channel)
	upstreamRevsPath := fmt.Sprintf("v2/conans/%s/%s/%s/%s/revisions", parsed.name, parsed.version, parsed.user, parsed.channel)
	if isPackage {
		prefix = fmt.Sprintf("conans/%s/%s/%s/%s/revisions/%s/packages/%s/revisions/", parsed.name, parsed.version, parsed.user, parsed.channel, parsed.rrev, parsed.pkgID)
		upstreamRevsPath = fmt.Sprintf("v2/conans/%s/%s/%s/%s/revisions/%s/packages/%s/revisions", parsed.name, parsed.version, parsed.user, parsed.channel, parsed.rrev, parsed.pkgID)
	}

	revTimes := make(map[string]time.Time)
	revRawTimes := make(map[string]string)

	addRev := func(rev string, ts time.Time, rawTS string) {
		if rev == "" {
			return
		}
		if existing, ok := revTimes[rev]; !ok || ts.After(existing) {
			revTimes[rev] = ts
			if rawTS != "" {
				revRawTimes[rev] = rawTS
			} else {
				revRawTimes[rev] = formatConanTime(ts)
			}
		}
	}

	collectLocal := func(repo domain.Repository) error {
		assets, err := rt.ListAssets(ctx, repo.ID, prefix, 10000)
		if err != nil {
			return err
		}
		for _, a := range assets {
			rest := strings.TrimPrefix(a.Path, prefix)
			idx := strings.IndexByte(rest, '/')
			if idx <= 0 {
				continue
			}
			rev := rest[:idx]
			ts := a.UpdatedAt
			if ts.IsZero() {
				ts = a.CreatedAt
			}
			if ts.IsZero() {
				ts = time.Now().UTC()
			}
			addRev(rev, ts, "")
		}
		return nil
	}

	collectProxy := func(repo domain.Repository) {
		_ = collectLocal(repo)
		up, err := rt.FetchUpstream(ctx, repo, upstreamRevsPath)
		if err != nil {
			return
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, 4<<20))
		if err != nil {
			return
		}
		var resp revisionsResponse
		if err := json.Unmarshal(raw, &resp); err == nil {
			for _, item := range resp.Revisions {
				ts := parseConanTime(item.Time)
				addRev(item.Revision, ts, item.Time)
			}
		}
	}

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		if err := collectLocal(req.Repository); err != nil {
			return nil, err
		}
	case domain.RepoTypeProxy:
		collectProxy(req.Repository)
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			return nil, err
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

	if len(revTimes) == 0 {
		return nil, nil
	}

	type revEntry struct {
		rev string
		ts  time.Time
		raw string
	}
	list := make([]revEntry, 0, len(revTimes))
	for rev, ts := range revTimes {
		list = append(list, revEntry{rev: rev, ts: ts, raw: revRawTimes[rev]})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].ts.Equal(list[j].ts) {
			return list[i].ts.After(list[j].ts)
		}
		return list[i].rev < list[j].rev
	})

	out := make([]revisionItem, 0, len(list))
	for _, e := range list {
		out = append(out, revisionItem{Revision: e.rev, Time: e.raw})
	}
	return out, nil
}

func (d *Driver) serveFilesList(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedConanRoute, rt spi.Runtime) {
	ctx := r.Context()
	prefix := parsed.cleanPath + "/"

	files := make(map[string]struct{})
	collectLocal := func(repo domain.Repository) error {
		assets, err := rt.ListAssets(ctx, repo.ID, prefix, 10000)
		if err != nil {
			return err
		}
		for _, a := range assets {
			rel := strings.TrimPrefix(a.Path, prefix)
			if rel != "" && !strings.HasPrefix(rel, "/") {
				files[rel] = struct{}{}
			}
		}
		return nil
	}

	collectProxy := func(repo domain.Repository) {
		_ = collectLocal(repo)
		up, err := rt.FetchUpstream(ctx, repo, parsed.upstreamPath)
		if err != nil {
			return
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, 4<<20))
		if err != nil {
			return
		}
		var resp filesListResponse
		if err := json.Unmarshal(raw, &resp); err == nil {
			for fname := range resp.Files {
				files[fname] = struct{}{}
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

	if len(files) == 0 {
		http.Error(w, "revision files not found", http.StatusNotFound)
		return
	}
	raw, _ := json.Marshal(filesListResponse{Files: files})
	writeJSON(w, r, raw)
}

func (d *Driver) serveSearch(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	ctx := r.Context()
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	refSet := make(map[string]struct{})

	collectLocal := func(repo domain.Repository) error {
		assets, err := rt.ListAssets(ctx, repo.ID, "conans/", 10000)
		if err != nil {
			return err
		}
		for _, a := range assets {
			if ref, ok := extractRefFromAssetPath(a.Path); ok && matchConanQuery(ref, query) {
				refSet[ref] = struct{}{}
			}
		}
		return nil
	}

	collectProxy := func(repo domain.Repository) {
		_ = collectLocal(repo)
		upPath := "v2/conans/search"
		if query != "" {
			upPath += "?q=" + url.QueryEscape(query)
		}
		up, err := rt.FetchUpstream(ctx, repo, upPath)
		if err != nil {
			return
		}
		defer up.Body.Close()
		if up.StatusCode != http.StatusOK {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(up.Body, 4<<20))
		if err != nil {
			return
		}
		var resp searchResponse
		if err := json.Unmarshal(raw, &resp); err == nil {
			for _, ref := range resp.Results {
				if matchConanQuery(ref, query) {
					refSet[ref] = struct{}{}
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

	results := make([]string, 0, len(refSet))
	for ref := range refSet {
		results = append(results, ref)
	}
	sort.Strings(results)

	raw, _ := json.Marshal(searchResponse{Results: results})
	writeJSON(w, r, raw)
}

func (d *Driver) tryProxyFile(w http.ResponseWriter, r *http.Request, repo domain.Repository, storedPath, upstreamPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
	ctx := r.Context()
	if _, err := rt.HeadAsset(ctx, repo, storedPath); err == nil {
		d.serveLocal(w, r, repo, storedPath, rt)
		return true
	}
	up, err := rt.FetchUpstream(ctx, repo, upstreamPath)
	if err != nil {
		return false
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return false
	}
	ct := up.ContentType
	if ct == "" {
		ct = conanContentType(storedPath)
	}
	if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   repo,
		RelPath:      storedPath,
		ContentType:  ct,
		Body:         up.Body,
		Coordinate:   coord,
		UpstreamETag: up.ETag,
		IsProxyCache: true,
	}); err != nil {
		return false
	}
	d.serveLocal(w, r, repo, storedPath, rt)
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
	endpoint := fmt.Sprintf("%s/repository/%s", strings.TrimRight(baseURL, "/"), repo.Name)
	snippets := []spi.ClientSnippet{
		{
			Title:       "Configure Conan v2 Remote & Login",
			Language:    "bash",
			Description: "Register this Arka Conan v2 remote and authenticate with your API token.",
			Content: fmt.Sprintf(`conan remote add arka %s
conan remote login arka <username> -p <YOUR_ARKA_API_TOKEN>`, endpoint),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Upload Conan Packages",
			Language:    "bash",
			Description: "Upload local Conan recipes and binary packages to Arka.",
			Content:     `conan upload "*" -r=arka --confirm`,
		})
	}
	return snippets
}

// --- Helpers ---

func extractRefFromAssetPath(assetPath string) (string, bool) {
	trimmed := strings.TrimPrefix(assetPath, "conans/")
	if trimmed == assetPath {
		return "", false
	}
	segs := strings.Split(trimmed, "/")
	if len(segs) < 5 {
		return "", false
	}
	return fmt.Sprintf("%s/%s@%s/%s", segs[0], segs[1], segs[2], segs[3]), true
}

func matchConanQuery(ref, query string) bool {
	q := strings.TrimSpace(query)
	if q == "" || q == "*" {
		return true
	}
	lRef := strings.ToLower(ref)
	lQ := strings.ToLower(q)
	if strings.Contains(lQ, "*") {
		return wildcardMatch(lQ, lRef)
	}
	return strings.Contains(lRef, lQ)
}

func wildcardMatch(pattern, s string) bool {
	pIdx, sIdx := 0, 0
	starIdx, matchIdx := -1, 0
	for sIdx < len(s) {
		if pIdx < len(pattern) && pattern[pIdx] == s[sIdx] {
			pIdx++
			sIdx++
		} else if pIdx < len(pattern) && pattern[pIdx] == '*' {
			starIdx = pIdx
			matchIdx = sIdx
			pIdx++
		} else if starIdx != -1 {
			pIdx = starIdx + 1
			matchIdx++
			sIdx = matchIdx
		} else {
			return false
		}
	}
	for pIdx < len(pattern) && pattern[pIdx] == '*' {
		pIdx++
	}
	return pIdx == len(pattern)
}

func isValidConanSeg(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	return !strings.ContainsAny(seg, "/\\ \t\r\n")
}

func formatConanTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format("2006-01-02T15:04:05.000+0000")
}

func parseConanTime(s string) time.Time {
	for _, layout := range []string{
		"2006-01-02T15:04:05.000+0000",
		"2006-01-02T15:04:05.000Z",
		time.RFC3339Nano,
		time.RFC3339,
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func conanContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".tgz"), strings.HasSuffix(p, ".tar.gz"):
		return "application/gzip"
	case strings.HasSuffix(p, ".py"), strings.HasSuffix(p, ".txt"):
		return "text/plain; charset=utf-8"
	case strings.HasSuffix(p, ".json"):
		return "application/json; charset=utf-8"
	default:
		if ext := path.Ext(p); ext != "" {
			if ct := mime.TypeByExtension(ext); ct != "" {
				return ct
			}
		}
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

func writeJSON(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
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
