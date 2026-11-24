package npm

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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

// Driver implements spi.FormatDriver for npm registries (scoped & unscoped packages, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "npm",
		DisplayName: "npm",
		Description: "npm registry supporting scoped (@scope/pkg) and unscoped packages, npm publish, packument merging, proxy tarball rewriting, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

// ParsePath validates and normalizes npm paths (including @scope%2fpkg encoded forms)
// and extracts package coordinates for tarballs.
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	cleaned, segs, err := normalizePath(relPath)
	if err != nil {
		return "", nil, err
	}

	// Unscoped tarball: {pkg}/-/{filename}
	if len(segs) == 3 && !strings.HasPrefix(segs[0], "@") && segs[1] == "-" {
		pkgName := segs[0]
		filename := segs[2]
		ver := extractVersionFromTarball(pkgName, filename)
		return cleaned, buildCoord("", pkgName, ver), nil
	}

	// Scoped tarball: @scope/{pkg}/-/{filename} (or @scope/{pkg}/-/@scope/{filename})
	if len(segs) >= 4 && strings.HasPrefix(segs[0], "@") && segs[2] == "-" {
		scope := segs[0]
		pkgName := segs[1]
		filename := segs[len(segs)-1]
		ver := extractVersionFromTarball(pkgName, filename)
		return cleaned, buildCoord(scope, pkgName, ver), nil
	}

	// Packument or metadata paths do not create standalone artifact records.
	return cleaned, nil, nil
}

// ImportAsset stores migrated npm tarballs and packuments cleanly.
func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}

	// If a bare package path is imported as JSON packument, normalize to {pkg}/packument.json.
	segs := strings.Split(cleanPath, "/")
	if isBarePackageSegs(segs) && (strings.Contains(contentType, "json") || contentType == "") {
		cleanPath = cleanPath + "/packument.json"
		if contentType == "" {
			contentType = "application/json"
		}
	}

	if contentType == "" {
		contentType = npmContentType(cleanPath)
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
	relPath := req.RelPath
	// Preserve encoded @scope%2fpkg if present in RawPath or RelPath.
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	segs := strings.Split(cleanPath, "/")

	// Handle npm CLI system & package-management endpoints under /repository/{repo}/-/...
	if len(segs) >= 2 && segs[0] == "-" {
		switch {
		case len(segs) == 2 && segs[1] == "ping":
			d.servePing(w, r)
			return
		case len(segs) == 2 && segs[1] == "whoami":
			d.serveWhoami(w, r, req)
			return
		case len(segs) == 3 && segs[1] == "v1" && segs[2] == "search":
			d.serveSearch(w, r, req, rt)
			return
		default:
			if distPkg, distTag, ok := parseDistTagsRoute(segs); ok {
				d.serveDistTags(w, r, req, distPkg, distTag, rt)
				return
			}
			writeJSONError(w, http.StatusNotFound, "npm endpoint not found")
			return
		}
	}

	isTarball := isTarballSegs(segs)
	pkg, scope, pkgName, isPkg := parsePackageFromSegs(segs)

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeDomainError(w, err)
			return
		}
		if isTarball {
			d.serveTarballRead(w, r, req, cleanPath, coord, rt)
			return
		}
		if isPkg {
			d.servePackumentRead(w, r, req, pkg, rt)
			return
		}
		// Direct packument.json read if requested explicitly.
		if strings.HasSuffix(cleanPath, "/packument.json") {
			pkgFromPack := strings.TrimSuffix(cleanPath, "/packument.json")
			d.servePackumentRead(w, r, req, pkgFromPack, rt)
			return
		}
		writeJSONError(w, http.StatusNotFound, "npm resource not found")

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "npm publish requires a hosted repository")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		if !isPkg {
			writeJSONError(w, http.StatusBadRequest, "invalid npm package path for publish")
			return
		}
		d.servePublish(w, r, req, pkg, scope, pkgName, rt)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "delete requires a hosted repository")
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		target := cleanPath
		if isPkg {
			target = pkg + "/packument.json"
		}
		if err := rt.DeleteAsset(r.Context(), req.Repository, target); err != nil {
			writeDomainError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

type publishAttachment struct {
	ContentType string `json:"content_type"`
	Data        string `json:"data"`
	Length      int64  `json:"length"`
}

func (d *Driver) servePublish(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, pkg, scope, pkgName string, rt spi.Runtime) {
	ctx := r.Context()

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read publish body")
		return
	}

	var incoming map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &incoming); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid npm publish JSON payload")
		return
	}

	// Parse _attachments
	var attachments map[string]publishAttachment
	if rawAtt, ok := incoming["_attachments"]; ok && len(rawAtt) > 0 {
		if err := json.Unmarshal(rawAtt, &attachments); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid _attachments payload")
			return
		}
	}

	// Parse incoming versions
	incomingVersions := make(map[string]map[string]json.RawMessage)
	if rawVers, ok := incoming["versions"]; ok && len(rawVers) > 0 {
		if err := json.Unmarshal(rawVers, &incomingVersions); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid versions payload")
			return
		}
	}

	// Map tarball filename -> version metadata so we can verify shasum/integrity and pick accurate coordinates.
	versionByFile := make(map[string]string)
	for ver, vObj := range incomingVersions {
		expectedFile := defaultTarballFilename(pkgName, ver)
		versionByFile[expectedFile] = ver
		if distMap, ok := parseDistMap(vObj); ok {
			if rawTB, ok := distMap["tarball"]; ok {
				var tbURL string
				if json.Unmarshal(rawTB, &tbURL) == nil && tbURL != "" {
					if base := path.Base(tbURL); base != "" && base != "." && base != "/" {
						versionByFile[base] = ver
					}
				}
			}
		}
	}

	// Track stored attachment filenames by version so we rewrite versions[v].dist.tarball accurately.
	storedFileByVersion := make(map[string]string)
	storedDigestByVersion := make(map[string]tarballDigests)

	for attKey, att := range attachments {
		tarballFilename := path.Base(strings.ReplaceAll(attKey, "\\", "/"))
		if tarballFilename == "" || tarballFilename == "." || tarballFilename == ".." {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid attachment filename %q", attKey))
			return
		}

		tarballBytes, err := base64.StdEncoding.DecodeString(att.Data)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid base64 data for attachment %q", attKey))
			return
		}

		ver := versionByFile[tarballFilename]
		if ver == "" {
			ver = extractVersionFromTarball(pkgName, tarballFilename)
		}

		// Verify shasum/integrity if present on the matching version manifest.
		var expectedSHA1 string
		if vObj, ok := incomingVersions[ver]; ok {
			if distMap, ok := parseDistMap(vObj); ok {
				if rawSum, ok := distMap["shasum"]; ok {
					var shasum string
					if json.Unmarshal(rawSum, &shasum) == nil && shasum != "" {
						expectedSHA1 = strings.TrimSpace(shasum)
					}
				}
				if rawInt, ok := distMap["integrity"]; ok {
					var integrity string
					if json.Unmarshal(rawInt, &integrity) == nil && integrity != "" {
						if err := verifySRI(integrity, tarballBytes); err != nil {
							writeDomainError(w, err)
							return
						}
					}
				}
			}
		}

		digests := computeTarballDigests(tarballBytes)
		if expectedSHA1 != "" && !strings.EqualFold(expectedSHA1, digests.sha1Hex) {
			writeDomainError(w, domain.ChecksumMismatch(fmt.Sprintf("shasum mismatch for %s: expected %s, got %s", tarballFilename, expectedSHA1, digests.sha1Hex)))
			return
		}

		ct := att.ContentType
		if ct == "" {
			ct = "application/gzip"
		}
		relTarballPath := fmt.Sprintf("%s/-/%s", pkg, tarballFilename)
		_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:   req.Repository,
			RelPath:      relTarballPath,
			ContentType:  ct,
			Body:         bytes.NewReader(tarballBytes),
			Coordinate:   buildCoord(scope, pkgName, ver),
			ExpectedSHA1: expectedSHA1,
		})
		if err != nil {
			writeDomainError(w, err)
			return
		}

		if ver != "" {
			storedFileByVersion[ver] = tarballFilename
			storedDigestByVersion[ver] = digests
		}
	}

	// Rewrite versions[v].dist.tarball (and populate shasum/integrity if missing).
	for ver, vObj := range incomingVersions {
		tarballFilename := storedFileByVersion[ver]
		if tarballFilename == "" {
			tarballFilename = resolveTarballFilename(pkgName, ver, vObj)
		}
		distMap, _ := parseDistMap(vObj)
		if distMap == nil {
			distMap = make(map[string]json.RawMessage)
		}
		tbURL := buildTarballURL(req.BaseURL, req.Repository.Name, pkg, tarballFilename)
		distMap["tarball"] = mustMarshalRaw(tbURL)
		if dig, ok := storedDigestByVersion[ver]; ok {
			if _, exists := distMap["shasum"]; !exists {
				distMap["shasum"] = mustMarshalRaw(dig.sha1Hex)
			}
			if _, exists := distMap["integrity"]; !exists {
				distMap["integrity"] = mustMarshalRaw(dig.sriSHA512)
			}
		}
		vObj["dist"] = mustMarshalRaw(distMap)
		incomingVersions[ver] = vObj
	}

	// Strip _attachments from persisted packument.
	delete(incoming, "_attachments")
	incoming["_id"] = mustMarshalRaw(pkg)
	incoming["name"] = mustMarshalRaw(pkg)
	incoming["versions"] = mustMarshalRaw(incomingVersions)

	// Load existing packument if present and merge.
	packumentPath := pkg + "/packument.json"
	merged := incoming
	if _, rc, err := rt.GetAsset(ctx, req.Repository, packumentPath); err == nil {
		existingBytes, readErr := io.ReadAll(rc)
		_ = rc.Close()
		if readErr == nil {
			var existing map[string]json.RawMessage
			if json.Unmarshal(existingBytes, &existing) == nil && existing != nil {
				merged = mergePackuments(existing, incoming, true)
			}
		}
	}

	// Update time metadata.
	nowISO := time.Now().UTC().Format(time.RFC3339Nano)
	timeMap := make(map[string]string)
	if rawTime, ok := merged["time"]; ok {
		_ = json.Unmarshal(rawTime, &timeMap)
	}
	if _, ok := timeMap["created"]; !ok {
		timeMap["created"] = nowISO
	}
	timeMap["modified"] = nowISO
	for ver := range incomingVersions {
		if _, ok := timeMap[ver]; !ok {
			timeMap[ver] = nowISO
		}
	}
	merged["time"] = mustMarshalRaw(timeMap)

	packumentBytes, err := json.Marshal(merged)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to serialize packument")
		return
	}

	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:  req.Repository,
		RelPath:     packumentPath,
		ContentType: "application/json",
		Body:        bytes.NewReader(packumentBytes),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}

	respBody, _ := json.Marshal(struct {
		OK bool   `json:"ok"`
		ID string `json:"id"`
	}{OK: true, ID: pkg})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(respBody)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBody)
}

func (d *Driver) servePackumentRead(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, pkg string, rt spi.Runtime) {
	raw, err := d.loadPackumentBytes(r.Context(), req, pkg, rt)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	rewritten := rewritePackumentTarballs(raw, req.BaseURL, req.Repository.Name, pkg)
	writeJSONBytes(w, r, rewritten)
}

func (d *Driver) loadPackumentBytes(ctx context.Context, req spi.ProtocolRequest, pkg string, rt spi.Runtime) ([]byte, error) {
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		raw, err := d.loadLocalPackument(ctx, req.Repository, pkg, rt)
		if err != nil {
			return nil, domain.NotFound("Not found")
		}
		return raw, nil

	case domain.RepoTypeProxy:
		raw, err := d.loadProxyPackument(ctx, req.Repository, pkg, req.BaseURL, rt)
		if err != nil {
			return nil, domain.NotFound("Not found")
		}
		return raw, nil

	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			return nil, err
		}
		var merged map[string]json.RawMessage
		for _, m := range members {
			var memberBytes []byte
			var mErr error
			switch m.Type {
			case domain.RepoTypeHosted:
				memberBytes, mErr = d.loadLocalPackument(ctx, m, pkg, rt)
			case domain.RepoTypeProxy:
				memberBytes, mErr = d.loadProxyPackument(ctx, m, pkg, req.BaseURL, rt)
			default:
				continue
			}
			if mErr != nil || len(memberBytes) == 0 {
				continue
			}
			var doc map[string]json.RawMessage
			if json.Unmarshal(memberBytes, &doc) != nil || doc == nil {
				continue
			}
			if merged == nil {
				merged = doc
			} else {
				// Earlier group members have higher priority; do not overwrite existing versions/dist-tags.
				merged = mergePackuments(merged, doc, false)
			}
		}
		if merged == nil {
			return nil, domain.NotFound("Not found")
		}
		out, err := json.Marshal(merged)
		if err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, domain.NotFound("Not found")
	}
}

// --- Real npm CLI Endpoints (/-/ping, /-/whoami, /-/v1/search, /-/package/{pkg}/dist-tags) ---

func (d *Driver) servePing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSONBytes(w, r, []byte("{}"))
}

func (d *Driver) serveWhoami(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !req.Principal.Authenticated || strings.TrimSpace(req.Principal.Username) == "" {
		writeDomainError(w, domain.Unauthorized("authentication required"))
		return
	}
	body, _ := json.Marshal(struct {
		Username string `json:"username"`
	}{Username: req.Principal.Username})
	writeJSONBytes(w, r, body)
}

type npmSearchPackage struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Keywords    []string `json:"keywords,omitempty"`
	Date        string   `json:"date,omitempty"`
}

type npmSearchObject struct {
	Package npmSearchPackage `json:"package"`
}

type npmSearchResponse struct {
	Objects []npmSearchObject `json:"objects"`
	Total   int               `json:"total"`
	Time    string            `json:"time"`
}

func (d *Driver) serveSearch(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx := r.Context()
	if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
		writeDomainError(w, err)
		return
	}

	queryText := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("text")))
	size := 20
	if rawSize := strings.TrimSpace(r.URL.Query().Get("size")); rawSize != "" {
		if parsed, err := strconv.Atoi(rawSize); err == nil && parsed > 0 {
			size = parsed
		}
	}
	if size > 250 {
		size = 250
	}
	from := 0
	if rawFrom := strings.TrimSpace(r.URL.Query().Get("from")); rawFrom != "" {
		if parsed, err := strconv.Atoi(rawFrom); err == nil && parsed > 0 {
			from = parsed
		}
	}

	var repos []domain.Repository
	switch req.Repository.Type {
	case domain.RepoTypeHosted, domain.RepoTypeProxy:
		repos = []domain.Repository{req.Repository}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		repos = members
	}

	seen := make(map[string]struct{})
	matched := make([]npmSearchObject, 0)

	for _, target := range repos {
		assets, err := rt.ListAssets(ctx, target.ID, "", 5000)
		if err != nil {
			continue
		}
		for _, asset := range assets {
			if !strings.HasSuffix(asset.Path, "/packument.json") {
				continue
			}
			pkgPath := strings.TrimSuffix(asset.Path, "/packument.json")
			if _, exists := seen[pkgPath]; exists {
				continue
			}
			raw, err := d.loadLocalPackument(ctx, target, pkgPath, rt)
			if err != nil || len(raw) == 0 {
				continue
			}
			summary, ok := extractSearchPackage(pkgPath, raw)
			if !ok {
				continue
			}
			seen[pkgPath] = struct{}{}
			if queryText != "" && !matchesSearchQuery(summary, queryText) {
				continue
			}
			matched = append(matched, npmSearchObject{Package: summary})
		}
	}

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Package.Name < matched[j].Package.Name
	})

	total := len(matched)
	if from > total {
		from = total
	}
	end := from + size
	if end > total {
		end = total
	}
	page := matched[from:end]
	if page == nil {
		page = make([]npmSearchObject, 0)
	}

	respBody, _ := json.Marshal(npmSearchResponse{
		Objects: page,
		Total:   total,
		Time:    time.Now().UTC().Format(time.RFC3339),
	})
	writeJSONBytes(w, r, respBody)
}

func extractSearchPackage(fallbackName string, raw []byte) (npmSearchPackage, bool) {
	var doc struct {
		Name        string                     `json:"name"`
		Description string                     `json:"description"`
		Keywords    []string                   `json:"keywords"`
		DistTags    map[string]string          `json:"dist-tags"`
		Versions    map[string]json.RawMessage `json:"versions"`
		Time        map[string]string          `json:"time"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return npmSearchPackage{}, false
	}
	name := strings.TrimSpace(doc.Name)
	if name == "" {
		name = fallbackName
	}
	version := strings.TrimSpace(doc.DistTags["latest"])
	if version == "" && len(doc.Versions) > 0 {
		keys := make([]string, 0, len(doc.Versions))
		for k := range doc.Versions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		version = keys[len(keys)-1]
	}

	desc := strings.TrimSpace(doc.Description)
	keywords := doc.Keywords
	if version != "" {
		if rawVer, ok := doc.Versions[version]; ok && len(rawVer) > 0 {
			var vMeta struct {
				Description string   `json:"description"`
				Keywords    []string `json:"keywords"`
			}
			if json.Unmarshal(rawVer, &vMeta) == nil {
				if desc == "" {
					desc = strings.TrimSpace(vMeta.Description)
				}
				if len(keywords) == 0 && len(vMeta.Keywords) > 0 {
					keywords = vMeta.Keywords
				}
			}
		}
	}

	date := doc.Time[version]
	if date == "" {
		date = doc.Time["modified"]
	}

	return npmSearchPackage{
		Name:        name,
		Version:     version,
		Description: desc,
		Keywords:    keywords,
		Date:        date,
	}, true
}

func matchesSearchQuery(pkg npmSearchPackage, q string) bool {
	if strings.Contains(strings.ToLower(pkg.Name), q) {
		return true
	}
	if strings.Contains(strings.ToLower(pkg.Description), q) {
		return true
	}
	for _, kw := range pkg.Keywords {
		if strings.Contains(strings.ToLower(kw), q) {
			return true
		}
	}
	return false
}

func parseDistTagsRoute(segs []string) (pkg, tag string, ok bool) {
	if len(segs) < 4 || segs[0] != "-" || segs[1] != "package" {
		return "", "", false
	}
	if strings.HasPrefix(segs[2], "@") {
		if len(segs) < 5 || len(segs[2]) <= 1 || segs[4] != "dist-tags" {
			return "", "", false
		}
		pkg = segs[2] + "/" + segs[3]
		if len(segs) == 5 {
			return pkg, "", true
		}
		if len(segs) == 6 {
			return pkg, segs[5], true
		}
		return "", "", false
	}
	if segs[3] != "dist-tags" {
		return "", "", false
	}
	pkg = segs[2]
	if len(segs) == 4 {
		return pkg, "", true
	}
	if len(segs) == 5 {
		return pkg, segs[4], true
	}
	return "", "", false
}

func (d *Driver) serveDistTags(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, pkg, tag string, rt spi.Runtime) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			writeDomainError(w, err)
			return
		}
		raw, err := d.loadPackumentBytes(ctx, req, pkg, rt)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "invalid stored packument")
			return
		}
		distTags := make(map[string]string)
		if rawTags, ok := doc["dist-tags"]; ok && len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &distTags)
		}
		if tag != "" {
			ver, exists := distTags[tag]
			if !exists {
				writeJSONError(w, http.StatusNotFound, "dist-tag not found")
				return
			}
			body, _ := json.Marshal(ver)
			writeJSONBytes(w, r, body)
			return
		}
		body, _ := json.Marshal(distTags)
		writeJSONBytes(w, r, body)

	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "dist-tags update requires a hosted repository")
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		raw, err := d.loadLocalPackument(ctx, req.Repository, pkg, rt)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "Not found")
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			writeJSONError(w, http.StatusInternalServerError, "invalid stored packument")
			return
		}
		versions := make(map[string]json.RawMessage)
		if rawVers, ok := doc["versions"]; ok && len(rawVers) > 0 {
			_ = json.Unmarshal(rawVers, &versions)
		}
		distTags := make(map[string]string)
		if rawTags, ok := doc["dist-tags"]; ok && len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &distTags)
		}

		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "failed to read dist-tag body")
			return
		}

		if tag != "" {
			ver, err := parseDistTagVersionBody(bodyBytes)
			if err != nil || ver == "" {
				writeJSONError(w, http.StatusBadRequest, "invalid version in dist-tag request")
				return
			}
			if _, exists := versions[ver]; !exists {
				writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("version %q does not exist for package %q", ver, pkg))
				return
			}
			distTags[tag] = ver
		} else {
			var incomingTags map[string]string
			if err := json.Unmarshal(bodyBytes, &incomingTags); err != nil || len(incomingTags) == 0 {
				writeJSONError(w, http.StatusBadRequest, "invalid dist-tags map payload")
				return
			}
			for tName, ver := range incomingTags {
				tName = strings.TrimSpace(tName)
				ver = strings.TrimSpace(ver)
				if tName == "" || ver == "" {
					writeJSONError(w, http.StatusBadRequest, "dist-tag name and version cannot be empty")
					return
				}
				if _, exists := versions[ver]; !exists {
					writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("version %q does not exist for package %q", ver, pkg))
					return
				}
			}
			for tName, ver := range incomingTags {
				distTags[strings.TrimSpace(tName)] = strings.TrimSpace(ver)
			}
		}

		if err := d.saveUpdatedDistTags(ctx, req.Repository, pkg, doc, distTags, rt); err != nil {
			writeDomainError(w, err)
			return
		}
		respBody, _ := json.Marshal(struct {
			OK       bool              `json:"ok"`
			DistTags map[string]string `json:"dist-tags"`
		}{OK: true, DistTags: distTags})
		writeJSONBytes(w, r, respBody)

	case http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			writeJSONError(w, http.StatusMethodNotAllowed, "dist-tags delete requires a hosted repository")
			return
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeDomainError(w, err)
			return
		}
		if tag == "" {
			writeJSONError(w, http.StatusBadRequest, "dist-tag name is required for delete")
			return
		}
		raw, err := d.loadLocalPackument(ctx, req.Repository, pkg, rt)
		if err != nil {
			writeJSONError(w, http.StatusNotFound, "Not found")
			return
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
			writeJSONError(w, http.StatusInternalServerError, "invalid stored packument")
			return
		}
		versions := make(map[string]json.RawMessage)
		if rawVers, ok := doc["versions"]; ok && len(rawVers) > 0 {
			_ = json.Unmarshal(rawVers, &versions)
		}
		distTags := make(map[string]string)
		if rawTags, ok := doc["dist-tags"]; ok && len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &distTags)
		}
		if tag == "latest" && (len(distTags) > 1 || len(versions) > 0) {
			writeJSONError(w, http.StatusBadRequest, "cannot delete latest dist-tag while package versions or other dist-tags exist")
			return
		}
		if _, exists := distTags[tag]; !exists {
			writeJSONError(w, http.StatusNotFound, "dist-tag not found")
			return
		}
		delete(distTags, tag)

		if err := d.saveUpdatedDistTags(ctx, req.Repository, pkg, doc, distTags, rt); err != nil {
			writeDomainError(w, err)
			return
		}
		respBody, _ := json.Marshal(struct {
			OK       bool              `json:"ok"`
			DistTags map[string]string `json:"dist-tags"`
		}{OK: true, DistTags: distTags})
		writeJSONBytes(w, r, respBody)

	default:
		w.Header().Set("Allow", "GET, HEAD, PUT, DELETE")
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func parseDistTagVersionBody(raw []byte) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", domain.InvalidInput("empty dist-tag version")
	}
	if trimmed[0] == '"' {
		var ver string
		if err := json.Unmarshal(trimmed, &ver); err != nil {
			return "", err
		}
		return strings.TrimSpace(ver), nil
	}
	if trimmed[0] == '{' || trimmed[0] == '[' {
		return "", domain.InvalidInput("expected JSON string version")
	}
	return strings.TrimSpace(string(trimmed)), nil
}

func (d *Driver) saveUpdatedDistTags(ctx context.Context, repo domain.Repository, pkg string, doc map[string]json.RawMessage, distTags map[string]string, rt spi.Runtime) error {
	doc["dist-tags"] = mustMarshalRaw(distTags)
	timeMap := make(map[string]string)
	if rawTime, ok := doc["time"]; ok && len(rawTime) > 0 {
		_ = json.Unmarshal(rawTime, &timeMap)
	}
	timeMap["modified"] = time.Now().UTC().Format(time.RFC3339Nano)
	doc["time"] = mustMarshalRaw(timeMap)

	updatedBytes, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:  repo,
		RelPath:     pkg + "/packument.json",
		ContentType: "application/json",
		Body:        bytes.NewReader(updatedBytes),
	})
	return err
}

func (d *Driver) loadLocalPackument(ctx context.Context, repo domain.Repository, pkg string, rt spi.Runtime) ([]byte, error) {
	_, rc, err := rt.GetAsset(ctx, repo, pkg+"/packument.json")
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

func (d *Driver) loadProxyPackument(ctx context.Context, repo domain.Repository, pkg, baseURL string, rt spi.Runtime) ([]byte, error) {
	packPath := pkg + "/packument.json"
	if cached, err := d.loadLocalPackument(ctx, repo, pkg, rt); err == nil {
		return cached, nil
	}

	up, err := rt.FetchUpstream(ctx, repo, pkg)
	if err != nil {
		return nil, err
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return nil, domain.NotFound("upstream npm packument not found")
	}
	rawBytes, err := io.ReadAll(up.Body)
	if err != nil {
		return nil, err
	}

	rewritten := rewritePackumentTarballs(rawBytes, baseURL, repo.Name, pkg)
	_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   repo,
		RelPath:      packPath,
		ContentType:  "application/json",
		Body:         bytes.NewReader(rewritten),
		UpstreamETag: up.ETag,
		IsProxyCache: true,
	})
	if err != nil {
		return nil, err
	}
	return rewritten, nil
}

func (d *Driver) serveTarballRead(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) {
	ctx := r.Context()
	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, cleanPath, rt)
	case domain.RepoTypeProxy:
		if !d.tryProxyTarball(w, r, req.Repository, cleanPath, coord, rt) {
			writeJSONError(w, http.StatusNotFound, "tarball not found")
		}
	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		for _, m := range members {
			if m.Type == domain.RepoTypeHosted {
				if _, err := rt.HeadAsset(ctx, m, cleanPath); err == nil {
					d.serveLocal(w, r, m, cleanPath, rt)
					return
				}
			} else if m.Type == domain.RepoTypeProxy {
				if d.tryProxyTarball(w, r, m, cleanPath, coord, rt) {
					return
				}
			}
		}
		writeJSONError(w, http.StatusNotFound, "tarball not found")
	}
}

func (d *Driver) tryProxyTarball(w http.ResponseWriter, r *http.Request, repo domain.Repository, cleanPath string, coord *spi.Coordinate, rt spi.Runtime) bool {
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
		ct = "application/gzip"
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
			writeDomainError(w, err)
			return
		}
		setAssetHeaders(w, asset)
		w.WriteHeader(http.StatusOK)
		return
	}
	asset, rc, err := rt.GetAsset(r.Context(), repo, cleanPath)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	defer rc.Close()
	setAssetHeaders(w, asset)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (d *Driver) ClientSnippets(baseURL string, repo domain.Repository) []spi.ClientSnippet {
	trimmedBase := strings.TrimRight(baseURL, "/")
	endpoint := fmt.Sprintf("%s/repository/%s/", trimmedBase, repo.Name)
	authPath := strings.TrimPrefix(strings.TrimPrefix(endpoint, "https:"), "http:")

	snippets := []spi.ClientSnippet{
		{
			Title:       ".npmrc Registry & Auth Token",
			Language:    "ini",
			Description: "Configure npm/pnpm/yarn to pull and authenticate against this Arka npm repository.",
			Content: fmt.Sprintf(`registry=%s
%s:_authToken=YOUR_ARKA_API_TOKEN`, endpoint, authPath),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Publish with npm",
			Language:    "bash",
			Description: "Publish scoped or unscoped packages directly to this hosted npm repository.",
			Content:     fmt.Sprintf("npm publish --registry=%s", endpoint),
		})
	}
	return snippets
}

// --- Helpers ---

func normalizePath(raw string) (string, []string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", nil, domain.InvalidInput("npm path cannot be empty")
	}
	unescaped, err := url.PathUnescape(trimmed)
	if err != nil {
		return "", nil, domain.InvalidInput("invalid url encoding in npm path")
	}
	if strings.Contains(unescaped, "\\") {
		return "", nil, domain.InvalidInput("invalid backslash in npm path")
	}
	unescaped = strings.Trim(unescaped, "/")
	if unescaped == "" {
		return "", nil, domain.InvalidInput("npm path cannot be empty")
	}
	segs := strings.Split(unescaped, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", nil, domain.InvalidInput("invalid segment in npm path")
		}
	}
	return path.Clean(unescaped), segs, nil
}

func isBarePackageSegs(segs []string) bool {
	if len(segs) == 1 && !strings.HasPrefix(segs[0], "@") {
		return true
	}
	if len(segs) == 2 && strings.HasPrefix(segs[0], "@") && len(segs[0]) > 1 {
		return true
	}
	return false
}

func isTarballSegs(segs []string) bool {
	if len(segs) == 3 && !strings.HasPrefix(segs[0], "@") && segs[1] == "-" {
		return true
	}
	if len(segs) >= 4 && strings.HasPrefix(segs[0], "@") && segs[2] == "-" {
		return true
	}
	return false
}

func parsePackageFromSegs(segs []string) (pkg, scope, pkgName string, ok bool) {
	if len(segs) == 1 && !strings.HasPrefix(segs[0], "@") {
		return segs[0], "", segs[0], true
	}
	if len(segs) == 2 && strings.HasPrefix(segs[0], "@") && len(segs[0]) > 1 {
		return segs[0] + "/" + segs[1], segs[0], segs[1], true
	}
	return "", "", "", false
}

func extractVersionFromTarball(pkgName, filename string) string {
	base := path.Base(filename)
	stem := strings.TrimSuffix(base, ".tgz")
	stem = strings.TrimSuffix(stem, ".tar.gz")
	if strings.HasPrefix(stem, pkgName+"-") {
		return strings.TrimPrefix(stem, pkgName+"-")
	}
	// Fallback: locate "-<digit>" boundary
	for i := 0; i < len(stem)-1; i++ {
		if stem[i] == '-' && stem[i+1] >= '0' && stem[i+1] <= '9' {
			return stem[i+1:]
		}
	}
	return ""
}

func defaultTarballFilename(pkgName, version string) string {
	return fmt.Sprintf("%s-%s.tgz", pkgName, version)
}

func resolveTarballFilename(pkgName, version string, vObj map[string]json.RawMessage) string {
	if distMap, ok := parseDistMap(vObj); ok {
		if rawTB, ok := distMap["tarball"]; ok {
			var tbURL string
			if json.Unmarshal(rawTB, &tbURL) == nil && tbURL != "" {
				if base := path.Base(tbURL); base != "" && base != "." && base != "/" {
					return base
				}
			}
		}
	}
	return defaultTarballFilename(pkgName, version)
}

func buildTarballURL(baseURL, repoName, pkg, filename string) string {
	base := strings.TrimRight(baseURL, "/")
	return fmt.Sprintf("%s/repository/%s/%s/-/%s", base, repoName, pkg, filename)
}

func rewritePackumentTarballs(raw []byte, baseURL, repoName, pkg string) []byte {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return raw
	}
	rawVers, ok := doc["versions"]
	if !ok || len(rawVers) == 0 {
		return raw
	}
	var versions map[string]map[string]json.RawMessage
	if err := json.Unmarshal(rawVers, &versions); err != nil {
		return raw
	}
	_, pkgName := splitScopeAndName(pkg)
	for ver, vObj := range versions {
		filename := resolveTarballFilename(pkgName, ver, vObj)
		distMap, _ := parseDistMap(vObj)
		if distMap == nil {
			distMap = make(map[string]json.RawMessage)
		}
		distMap["tarball"] = mustMarshalRaw(buildTarballURL(baseURL, repoName, pkg, filename))
		vObj["dist"] = mustMarshalRaw(distMap)
		versions[ver] = vObj
	}
	doc["versions"] = mustMarshalRaw(versions)
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
}

func mergePackuments(base, overlay map[string]json.RawMessage, overwrite bool) map[string]json.RawMessage {
	res := make(map[string]json.RawMessage, len(base)+len(overlay))
	for k, v := range base {
		res[k] = v
	}
	for k, v := range overlay {
		if k == "versions" || k == "dist-tags" || k == "time" || k == "_attachments" {
			continue
		}
		if overwrite {
			res[k] = v
		} else if _, exists := res[k]; !exists {
			res[k] = v
		}
	}

	// Merge versions
	baseVers := make(map[string]json.RawMessage)
	if raw, ok := base["versions"]; ok {
		_ = json.Unmarshal(raw, &baseVers)
	}
	overVers := make(map[string]json.RawMessage)
	if raw, ok := overlay["versions"]; ok {
		_ = json.Unmarshal(raw, &overVers)
	}
	for ver, val := range overVers {
		if overwrite {
			baseVers[ver] = val
		} else if _, exists := baseVers[ver]; !exists {
			baseVers[ver] = val
		}
	}
	res["versions"] = mustMarshalRaw(baseVers)

	// Merge dist-tags
	baseTags := make(map[string]string)
	if raw, ok := base["dist-tags"]; ok {
		_ = json.Unmarshal(raw, &baseTags)
	}
	overTags := make(map[string]string)
	if raw, ok := overlay["dist-tags"]; ok {
		_ = json.Unmarshal(raw, &overTags)
	}
	for tag, ver := range overTags {
		if overwrite {
			baseTags[tag] = ver
		} else if _, exists := baseTags[tag]; !exists {
			baseTags[tag] = ver
		}
	}
	if len(baseTags) > 0 {
		res["dist-tags"] = mustMarshalRaw(baseTags)
	}

	// Merge time
	baseTime := make(map[string]string)
	if raw, ok := base["time"]; ok {
		_ = json.Unmarshal(raw, &baseTime)
	}
	overTime := make(map[string]string)
	if raw, ok := overlay["time"]; ok {
		_ = json.Unmarshal(raw, &overTime)
	}
	for k, v := range overTime {
		if overwrite {
			baseTime[k] = v
		} else if _, exists := baseTime[k]; !exists {
			baseTime[k] = v
		}
	}
	if len(baseTime) > 0 {
		res["time"] = mustMarshalRaw(baseTime)
	}

	return res
}

func splitScopeAndName(pkg string) (scope, name string) {
	if strings.HasPrefix(pkg, "@") {
		if idx := strings.IndexByte(pkg, '/'); idx > 0 {
			return pkg[:idx], pkg[idx+1:]
		}
	}
	return "", pkg
}

func parseDistMap(vObj map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	rawDist, ok := vObj["dist"]
	if !ok || len(rawDist) == 0 {
		return nil, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(rawDist, &m); err != nil {
		return nil, false
	}
	return m, true
}

func buildCoord(scope, pkgName, version string) *spi.Coordinate {
	attrs, _ := json.Marshal(struct {
		Scope   string `json:"scope,omitempty"`
		Name    string `json:"name"`
		Version string `json:"version"`
	}{
		Scope:   scope,
		Name:    pkgName,
		Version: version,
	})
	return &spi.Coordinate{
		Namespace:  scope,
		Name:       pkgName,
		Version:    version,
		Attributes: attrs,
	}
}

type tarballDigests struct {
	sha1Hex   string
	sriSHA512 string
}

func computeTarballDigests(data []byte) tarballDigests {
	s1 := sha1.Sum(data)
	s512 := sha512.Sum512(data)
	return tarballDigests{
		sha1Hex:   hex.EncodeToString(s1[:]),
		sriSHA512: "sha512-" + base64.StdEncoding.EncodeToString(s512[:]),
	}
}

func verifySRI(integrity string, data []byte) error {
	for _, token := range strings.Fields(integrity) {
		algo, encoded, ok := strings.Cut(token, "-")
		if !ok {
			continue
		}
		var got string
		switch strings.ToLower(algo) {
		case "sha512":
			sum := sha512.Sum512(data)
			got = base64.StdEncoding.EncodeToString(sum[:])
		case "sha256":
			sum := sha256.Sum256(data)
			got = base64.StdEncoding.EncodeToString(sum[:])
		case "sha1":
			sum := sha1.Sum(data)
			got = base64.StdEncoding.EncodeToString(sum[:])
		default:
			continue
		}
		if got == encoded {
			return nil
		}
		return domain.ChecksumMismatch(fmt.Sprintf("integrity %s mismatch", algo))
	}
	return nil
}

func mustMarshalRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return json.RawMessage(b)
}

func npmContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".json"):
		return "application/json"
	case strings.HasSuffix(p, ".tgz"), strings.HasSuffix(p, ".tar.gz"):
		return "application/gzip"
	default:
		return "application/octet-stream"
	}
}

func setAssetHeaders(w http.ResponseWriter, asset domain.Asset) {
	w.Header().Set("Content-Type", asset.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(asset.SizeBytes, 10))
	if asset.SHA1 != "" {
		w.Header().Set("ETag", fmt.Sprintf(`"%s"`, asset.SHA1))
		w.Header().Set("X-Checksum-Sha1", asset.SHA1)
	}
	if asset.SHA256 != "" {
		w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	}
	if asset.MD5 != "" {
		w.Header().Set("X-Checksum-Md5", asset.MD5)
	}
}

func writeJSONBytes(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	body, _ := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: msg})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func writeDomainError(w http.ResponseWriter, err error) {
	if de, ok := domain.AsError(err); ok {
		if de.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Arka"`)
		}
		writeJSONError(w, de.Status, de.Message)
		return
	}
	writeJSONError(w, http.StatusInternalServerError, "internal server error")
}
