package helm

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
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

const maxChartArchiveBytes = 128 << 20 // 128 MiB

var chartNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// Driver implements spi.FormatDriver for Helm Chart repositories (index.yaml, PUT /charts/*.tgz, ChartMuseum POST /api/charts, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{ cache spi.MetadataFileCache }

var _ spi.FormatDriver = (*Driver)(nil)

func (*Driver) AllowsOverwrite(key string) bool { return key == "index.yaml" }

func New() *Driver { return &Driver{} }

func (d *Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{
		Name:        "helm",
		DisplayName: "Helm Charts",
		Description: "Helm Chart repository with dynamic v1 index.yaml generation, PUT /charts/{file}.tgz and ChartMuseum POST /api/charts uploads, Hosted, Proxy, Group, and Nexus 3 /repository/{name}/ compatibility.",
		Capabilities: spi.FormatCapabilities{
			Hosted:          true,
			Proxy:           true,
			Group:           true,
			NexusPathCompat: true, HostedDirectoryDelete: true,
		},
	}
}

func (d *Driver) ValidateConfig(_ json.RawMessage) error { return nil }

// ChartMeta holds extracted fields from a Helm Chart.yaml.
type ChartMeta struct {
	APIVersion  string `json:"apiVersion,omitempty"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	AppVersion  string `json:"appVersion,omitempty"`
	Type        string `json:"type,omitempty"`
	Home        string `json:"home,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Deprecated  bool   `json:"deprecated,omitempty"`
}

type routeKind int

const (
	routeInvalid routeKind = iota
	routeIndex
	routeChartFile
	routeAPICharts
	routeAPIDeleteChart
)

type parsedHelmRoute struct {
	kind      routeKind
	cleanPath string
	filename  string
	chartName string
	version   string
}

func parseHelmRoute(relPath string) (parsedHelmRoute, error) {
	trimmed := strings.TrimSpace(relPath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return parsedHelmRoute{}, domain.InvalidInput("helm path cannot be empty")
	}
	if strings.Contains(trimmed, "\\") {
		return parsedHelmRoute{}, domain.InvalidInput("backslashes are not allowed in helm path")
	}
	segs := strings.Split(trimmed, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return parsedHelmRoute{}, domain.InvalidInput("invalid path segment in helm path")
		}
	}

	if trimmed == "index.yaml" {
		return parsedHelmRoute{kind: routeIndex, cleanPath: "index.yaml"}, nil
	}

	if len(segs) == 2 && segs[0] == "api" && segs[1] == "charts" {
		return parsedHelmRoute{kind: routeAPICharts, cleanPath: "api/charts"}, nil
	}

	if len(segs) == 4 && segs[0] == "api" && segs[1] == "charts" {
		name, ver := segs[2], segs[3]
		if !isValidChartName(name) || !isValidVersion(ver) {
			return parsedHelmRoute{}, domain.InvalidInput("invalid chart name or version")
		}
		return parsedHelmRoute{
			kind:      routeAPIDeleteChart,
			cleanPath: fmt.Sprintf("charts/%s-%s.tgz", name, ver),
			chartName: name,
			version:   ver,
		}, nil
	}

	if len(segs) == 2 && segs[0] == "charts" && strings.HasSuffix(segs[1], ".tgz") {
		file := segs[1]
		name, ver := splitChartFilename(file)
		return parsedHelmRoute{
			kind:      routeChartFile,
			cleanPath: "charts/" + file,
			filename:  file,
			chartName: name,
			version:   ver,
		}, nil
	}

	// Allow root-level {file}.tgz mapped to charts/{file}.tgz for compatibility with static Helm repos.
	if len(segs) == 1 && strings.HasSuffix(segs[0], ".tgz") {
		file := segs[0]
		name, ver := splitChartFilename(file)
		return parsedHelmRoute{
			kind:      routeChartFile,
			cleanPath: "charts/" + file,
			filename:  file,
			chartName: name,
			version:   ver,
		}, nil
	}

	return parsedHelmRoute{}, domain.InvalidInput(fmt.Sprintf("invalid helm path %q", relPath))
}

func buildCoord(meta ChartMeta) *spi.Coordinate {
	attrs, _ := json.Marshal(meta)
	return &spi.Coordinate{
		Name:       meta.Name,
		Version:    meta.Version,
		Attributes: attrs,
	}
}

// ParsePath validates Helm repository paths and extracts coordinates for chart archives.
func (d *Driver) ParsePath(relPath string) (string, *spi.Coordinate, error) {
	parsed, err := parseHelmRoute(relPath)
	if err != nil {
		return "", nil, err
	}
	if parsed.kind == routeChartFile && parsed.chartName != "" && parsed.version != "" {
		return parsed.cleanPath, buildCoord(ChartMeta{Name: parsed.chartName, Version: parsed.version}), nil
	}
	return parsed.cleanPath, nil, nil
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, relPath string, contentType string, body io.Reader, expectedSHA256 string) (domain.Asset, error) {
	cleanPath, coord, err := d.ParsePath(relPath)
	if err != nil {
		return domain.Asset{}, err
	}
	if strings.HasSuffix(cleanPath, ".tgz") {
		raw, err := io.ReadAll(io.LimitReader(body, maxChartArchiveBytes+1))
		if err != nil {
			return domain.Asset{}, err
		}
		if len(raw) > maxChartArchiveBytes {
			return domain.Asset{}, domain.InvalidInput("Helm chart archive exceeds the import size limit")
		}
		if meta, err := ExtractChartMeta(raw); err == nil && meta.Name != "" && meta.Version != "" {
			cleanPath = fmt.Sprintf("charts/%s-%s.tgz", meta.Name, meta.Version)
			coord = buildCoord(meta)
		}
		if contentType == "" {
			contentType = "application/gzip"
		}
		return rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:     repo,
			RelPath:        cleanPath,
			ContentType:    contentType,
			Body:           bytes.NewReader(raw),
			Coordinate:     coord,
			ExpectedSHA256: expectedSHA256,
		})
	}
	if contentType == "" {
		contentType = helmContentType(cleanPath)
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
	parsed, err := parseHelmRoute(req.RelPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	switch parsed.kind {
	case routeIndex:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
			writeError(w, err)
			return
		}
		d.serveIndex(w, r, req, rt)

	case routeAPICharts:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "chart uploads are only supported on hosted repositories", http.StatusMethodNotAllowed)
			return
		}
		if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
			writeError(w, err)
			return
		}
		d.serveChartMuseumUpload(w, r, req.Repository, rt)

	case routeAPIDeleteChart:
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", "DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "chart deletes are only supported on hosted repositories", http.StatusMethodNotAllowed)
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
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"deleted":true}`))

	case routeChartFile:
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermRead); err != nil {
				writeError(w, err)
				return
			}
			d.serveChartDownload(w, r, req, parsed, rt)

		case http.MethodPut:
			if req.Repository.Type != domain.RepoTypeHosted {
				http.Error(w, "chart uploads are only supported on hosted repositories", http.StatusMethodNotAllowed)
				return
			}
			if err := rt.Authorize(r.Context(), req.Principal, req.Repository, domain.PermWrite); err != nil {
				writeError(w, err)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, maxChartArchiveBytes))
			if err != nil {
				http.Error(w, "failed to read chart archive", http.StatusBadRequest)
				return
			}
			asset, err := d.storeChartArchive(r.Context(), req.Repository, raw, strings.TrimSpace(r.Header.Get("X-Checksum-Sha256")), rt)
			if err != nil {
				writeError(w, err)
				return
			}
			setHeaders(w, asset)
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusCreated)

		case http.MethodDelete:
			if req.Repository.Type != domain.RepoTypeHosted {
				http.Error(w, "chart deletes are only supported on hosted repositories", http.StatusMethodNotAllowed)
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
}

func (d *Driver) serveChartMuseumUpload(w http.ResponseWriter, r *http.Request, repo domain.Repository, rt spi.Runtime) {
	var raw []byte
	var err error

	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "invalid multipart/form-data payload", http.StatusBadRequest)
			return
		}
		f, _, err := r.FormFile("chart")
		if err != nil {
			http.Error(w, "missing multipart form field 'chart'", http.StatusBadRequest)
			return
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, maxChartArchiveBytes))
		if err != nil {
			http.Error(w, "failed to read chart upload", http.StatusBadRequest)
			return
		}
	} else {
		raw, err = io.ReadAll(io.LimitReader(r.Body, maxChartArchiveBytes))
		if err != nil {
			http.Error(w, "failed to read chart body", http.StatusBadRequest)
			return
		}
	}

	asset, err := d.storeChartArchive(r.Context(), repo, raw, strings.TrimSpace(r.Header.Get("X-Checksum-Sha256")), rt)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Checksum-Sha256", asset.SHA256)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"saved":true}`))
}

func (d *Driver) storeChartArchive(ctx context.Context, repo domain.Repository, raw []byte, expectedSHA256 string, rt spi.Runtime) (domain.Asset, error) {
	if len(raw) == 0 {
		return domain.Asset{}, domain.InvalidInput("chart archive cannot be empty")
	}
	meta, err := ExtractChartMeta(raw)
	if err != nil {
		return domain.Asset{}, domain.InvalidInput(fmt.Sprintf("invalid helm chart archive: %v", err))
	}
	if !isValidChartName(meta.Name) {
		return domain.Asset{}, domain.InvalidInput(fmt.Sprintf("invalid chart name %q in Chart.yaml", meta.Name))
	}
	if !isValidVersion(meta.Version) {
		return domain.Asset{}, domain.InvalidInput(fmt.Sprintf("invalid chart version %q in Chart.yaml", meta.Version))
	}

	storedPath := fmt.Sprintf("charts/%s-%s.tgz", meta.Name, meta.Version)
	return rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:     repo,
		RelPath:        storedPath,
		ContentType:    "application/gzip",
		Body:           bytes.NewReader(raw),
		Coordinate:     buildCoord(meta),
		ExpectedSHA256: expectedSHA256,
	})
}

func (d *Driver) serveChartDownload(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, parsed parsedHelmRoute, rt spi.Runtime) {
	ctx := r.Context()
	storedPath := parsed.cleanPath
	var coord *spi.Coordinate
	if parsed.chartName != "" && parsed.version != "" {
		coord = buildCoord(ChartMeta{Name: parsed.chartName, Version: parsed.version})
	}

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		d.serveLocal(w, r, req.Repository, storedPath, rt)
	case domain.RepoTypeProxy:
		if !d.tryProxyChart(w, r, req.Repository, storedPath, parsed.filename, coord, rt) {
			http.Error(w, "helm chart not found", http.StatusNotFound)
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
				if d.tryProxyChart(w, r, m, storedPath, parsed.filename, coord, rt) {
					return
				}
			}
		}
		http.Error(w, "helm chart not found", http.StatusNotFound)
	}
}

func (d *Driver) tryProxyChart(w http.ResponseWriter, r *http.Request, repo domain.Repository, storedPath, filename string, coord *spi.Coordinate, rt spi.Runtime) bool {
	_, found, err := spi.ResolveProxyAsset(r.Context(), rt, repo, storedPath, spi.ProxyCacheOptions{
		Coordinate:    coord,
		ContentType:   "application/gzip",
		UpstreamPaths: []string{storedPath, filename},
		MaxBytes:      maxChartArchiveBytes,
		InspectCoordinate: func(raw []byte) *spi.Coordinate {
			if meta, err := ExtractChartMeta(raw); err == nil {
				return buildCoord(meta)
			}
			return nil
		},
	})
	if err != nil || !found {
		return false
	}
	d.serveLocal(w, r, repo, storedPath, rt)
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
			Title:       "Add & Pull from Helm Repository",
			Language:    "bash",
			Description: "Register this Arka Helm repository, refresh index.yaml, and pull charts.",
			Content: fmt.Sprintf(`helm repo add arka %s
helm repo update
helm pull arka/<chart-name> --version <version>`, endpoint),
		},
	}
	if repo.Type == "" || repo.Type == domain.RepoTypeHosted {
		snippets = append(snippets, spi.ClientSnippet{
			Title:       "Upload Helm Chart (curl / ChartMuseum API)",
			Language:    "bash",
			Description: "Upload packaged .tgz charts via PUT or ChartMuseum-compatible POST /api/charts.",
			Content: fmt.Sprintf(`# Upload via PUT
curl -fS -u <user>:<token> --upload-file mychart-0.1.0.tgz %s/charts/mychart-0.1.0.tgz

# Or upload via ChartMuseum API
curl -fS -u <user>:<token> -F "chart=@mychart-0.1.0.tgz" %s/api/charts`, endpoint, endpoint),
		})
	}
	return snippets
}

// --- Chart.yaml & index.yaml helpers ---

// ExtractChartMeta inspects a gzipped tar (.tgz) Helm chart archive and extracts its root Chart.yaml metadata.
func ExtractChartMeta(tgzBytes []byte) (ChartMeta, error) {
	return extractChartMeta(bytes.NewReader(tgzBytes))
}
func extractChartMeta(src io.Reader) (ChartMeta, error) {
	gzr, err := gzip.NewReader(src)
	if err != nil {
		return ChartMeta{}, fmt.Errorf("open gzip stream: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ChartMeta{}, fmt.Errorf("read tar header: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		cleaned := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		parts := strings.Split(cleaned, "/")
		// Match Chart.yaml at root or <chart-dir>/Chart.yaml (ignore nested subchart charts/*/Chart.yaml).
		if (len(parts) == 1 && parts[0] == "Chart.yaml") || (len(parts) == 2 && parts[1] == "Chart.yaml") {
			raw, err := io.ReadAll(io.LimitReader(tr, 2<<20))
			if err != nil {
				return ChartMeta{}, fmt.Errorf("read Chart.yaml: %w", err)
			}
			meta := parseChartYAML(string(raw))
			if meta.Name == "" || meta.Version == "" {
				return ChartMeta{}, fmt.Errorf("Chart.yaml missing required name or version")
			}
			return meta, nil
		}
	}
	return ChartMeta{}, fmt.Errorf("Chart.yaml not found in chart archive")
}

func parseChartYAML(content string) ChartMeta {
	var meta ChartMeta
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || trimmed == "---" {
			continue
		}
		// Only inspect top-level keys (0 leading indentation).
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:colon])
		rawVal := strings.TrimSpace(line[colon+1:])

		var val string
		if rawVal == "|" || rawVal == "|-" || rawVal == ">" || rawVal == ">-" {
			var block []string
			for i+1 < len(lines) {
				next := lines[i+1]
				if strings.TrimSpace(next) == "" {
					block = append(block, "")
					i++
					continue
				}
				if strings.HasPrefix(next, " ") || strings.HasPrefix(next, "\t") {
					block = append(block, strings.TrimSpace(next))
					i++
					continue
				}
				break
			}
			sep := " "
			if strings.HasPrefix(rawVal, "|") {
				sep = "\n"
			}
			val = strings.TrimSpace(strings.Join(block, sep))
		} else {
			val = unquoteYAMLScalar(rawVal)
		}

		switch key {
		case "apiVersion":
			meta.APIVersion = val
		case "name":
			meta.Name = val
		case "version":
			meta.Version = val
		case "description":
			meta.Description = val
		case "appVersion":
			meta.AppVersion = val
		case "type":
			meta.Type = val
		case "home":
			meta.Home = val
		case "icon":
			meta.Icon = val
		case "deprecated":
			meta.Deprecated = strings.EqualFold(val, "true")
		}
	}
	return meta
}

func splitChartFilename(filename string) (name, version string) {
	base := strings.TrimSuffix(filename, ".tgz")
	// Standard Helm naming: {name}-{version}.tgz where version starts with a digit after '-'.
	for i := len(base) - 1; i > 0; i-- {
		if base[i] == '-' && i+1 < len(base) && base[i+1] >= '0' && base[i+1] <= '9' {
			// Check if earlier dash looks like prerelease (e.g. my-app-1.0.0-rc.1)
			candName := base[:i]
			candVer := base[i+1:]
			// Prefer the leftmost dash followed by a semver-like digit segment
			if prevIdx := findVersionDash(base); prevIdx > 0 {
				return base[:prevIdx], base[prevIdx+1:]
			}
			return candName, candVer
		}
	}
	return "", ""
}

func findVersionDash(base string) int {
	for i := 1; i < len(base)-1; i++ {
		if base[i] == '-' && base[i+1] >= '0' && base[i+1] <= '9' {
			rest := base[i+1:]
			if strings.Contains(rest, ".") {
				return i
			}
		}
	}
	return -1
}

func compareSemver(a, b string) int {
	pa := parseNumericSemver(strings.TrimPrefix(a, "v"))
	pb := parseNumericSemver(strings.TrimPrefix(b, "v"))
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
	if pa.pre == pb.pre {
		return strings.Compare(a, b)
	}
	if pa.pre == "" {
		return 1
	}
	if pb.pre == "" {
		return -1
	}
	return strings.Compare(pa.pre, pb.pre)
}

type numSemver struct {
	valid bool
	major int
	minor int
	patch int
	pre   string
}

func parseNumericSemver(s string) numSemver {
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return numSemver{}
	}
	maj, err := strconv.Atoi(parts[0])
	if err != nil {
		return numSemver{}
	}
	min, err := strconv.Atoi(parts[1])
	if err != nil {
		return numSemver{}
	}
	var pat int
	if len(parts) == 3 {
		pat, err = strconv.Atoi(parts[2])
		if err != nil {
			return numSemver{}
		}
	}
	return numSemver{valid: true, major: maj, minor: min, patch: pat, pre: pre}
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

func isValidChartName(name string) bool {
	return name != "" && len(name) <= 128 && chartNameRe.MatchString(name)
}

func isValidVersion(ver string) bool {
	if ver == "" || ver == "." || ver == ".." {
		return false
	}
	return !strings.ContainsAny(ver, "/\\ \t\r\n")
}

func helmContentType(p string) string {
	switch {
	case strings.HasSuffix(p, ".yaml"), strings.HasSuffix(p, ".yml"):
		return "application/x-yaml"
	case strings.HasSuffix(p, ".tgz"):
		return "application/gzip"
	default:
		return "application/octet-stream"
	}
}

func writeError(w http.ResponseWriter, err error) {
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
