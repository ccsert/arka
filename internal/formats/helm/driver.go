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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxChartArchiveBytes = 128 << 20 // 128 MiB

var chartNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// Driver implements spi.FormatDriver for Helm Chart repositories (index.yaml, PUT /charts/*.tgz, ChartMuseum POST /api/charts, Hosted/Proxy/Group, Nexus 3 compatible).
type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)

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
			NexusPathCompat: true,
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

type indexEntry struct {
	APIVersion  string
	AppVersion  string
	Created     string
	Description string
	Digest      string
	Name        string
	URLs        []string
	Version     string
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
		raw, err := io.ReadAll(io.LimitReader(body, maxChartArchiveBytes))
		if err != nil {
			return domain.Asset{}, err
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

func (d *Driver) serveIndex(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	ctx := r.Context()

	switch req.Repository.Type {
	case domain.RepoTypeHosted:
		entries, err := d.collectHostedEntries(ctx, req.Repository, rt)
		if err != nil {
			writeError(w, err)
			return
		}
		yamlBytes := renderIndexYAML(entries)
		writeYAML(w, r, yamlBytes)

	case domain.RepoTypeProxy:
		raw, ok := d.getOrFetchProxyIndex(ctx, req.Repository, rt)
		if !ok {
			http.Error(w, "upstream helm index.yaml not found", http.StatusNotFound)
			return
		}
		// Normalize URLs so clients download through Arka proxy.
		entries := parseIndexYAML(raw)
		if len(entries) > 0 {
			yamlBytes := renderIndexYAML(entries)
			writeYAML(w, r, yamlBytes)
			return
		}
		writeYAML(w, r, raw)

	case domain.RepoTypeGroup:
		members, err := rt.ResolveGroupMembers(ctx, req.Repository, req.Principal)
		if err != nil {
			writeError(w, err)
			return
		}
		merged := make(map[string][]indexEntry)
		seen := make(map[string]struct{})
		addEntries := func(src map[string][]indexEntry) {
			for chartName, list := range src {
				for _, e := range list {
					if e.Name == "" {
						e.Name = chartName
					}
					key := e.Name + "@" + e.Version
					if _, exists := seen[key]; exists {
						continue
					}
					seen[key] = struct{}{}
					merged[e.Name] = append(merged[e.Name], e)
				}
			}
		}

		for _, m := range members {
			switch m.Type {
			case domain.RepoTypeHosted:
				if entries, err := d.collectHostedEntries(ctx, m, rt); err == nil {
					addEntries(entries)
				}
			case domain.RepoTypeProxy:
				if raw, ok := d.getOrFetchProxyIndex(ctx, m, rt); ok {
					addEntries(parseIndexYAML(raw))
				}
			}
		}
		writeYAML(w, r, renderIndexYAML(merged))
	}
}

func (d *Driver) collectHostedEntries(ctx context.Context, repo domain.Repository, rt spi.Runtime) (map[string][]indexEntry, error) {
	assets, err := rt.ListAssets(ctx, repo.ID, "charts/", 10000)
	if err != nil {
		return nil, err
	}
	entries := make(map[string][]indexEntry)
	for _, a := range assets {
		if !strings.HasSuffix(a.Path, ".tgz") {
			continue
		}
		var meta ChartMeta
		if _, rc, err := rt.GetAsset(ctx, repo, a.Path); err == nil {
			raw, readErr := io.ReadAll(io.LimitReader(rc, maxChartArchiveBytes))
			_ = rc.Close()
			if readErr == nil {
				if extracted, parseErr := ExtractChartMeta(raw); parseErr == nil {
					meta = extracted
				}
			}
		}
		if meta.Name == "" || meta.Version == "" {
			name, ver := splitChartFilename(path.Base(a.Path))
			if meta.Name == "" {
				meta.Name = name
			}
			if meta.Version == "" {
				meta.Version = ver
			}
		}
		if meta.Name == "" || meta.Version == "" {
			continue
		}
		if meta.APIVersion == "" {
			meta.APIVersion = "v2"
		}
		created := a.CreatedAt
		if created.IsZero() {
			created = time.Now().UTC()
		}
		entries[meta.Name] = append(entries[meta.Name], indexEntry{
			APIVersion:  meta.APIVersion,
			AppVersion:  meta.AppVersion,
			Created:     created.UTC().Format(time.RFC3339),
			Description: meta.Description,
			Digest:      a.SHA256,
			Name:        meta.Name,
			URLs:        []string{a.Path},
			Version:     meta.Version,
		})
	}
	return entries, nil
}

func (d *Driver) getOrFetchProxyIndex(ctx context.Context, repo domain.Repository, rt spi.Runtime) ([]byte, bool) {
	if _, rc, err := rt.GetAsset(ctx, repo, "index.yaml"); err == nil {
		raw, readErr := io.ReadAll(io.LimitReader(rc, 32<<20))
		_ = rc.Close()
		if readErr == nil && len(raw) > 0 {
			return raw, true
		}
	}
	up, err := rt.FetchUpstream(ctx, repo, "index.yaml")
	if err != nil {
		return nil, false
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(up.Body, 32<<20))
	if err != nil {
		return nil, false
	}
	_, _ = rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   repo,
		RelPath:      "index.yaml",
		ContentType:  "application/x-yaml",
		Body:         bytes.NewReader(raw),
		UpstreamETag: up.ETag,
		IsProxyCache: true,
	})
	return raw, true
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
	ctx := r.Context()
	if _, err := rt.HeadAsset(ctx, repo, storedPath); err == nil {
		d.serveLocal(w, r, repo, storedPath, rt)
		return true
	}
	up, err := rt.FetchUpstream(ctx, repo, storedPath)
	if err != nil || up.StatusCode != http.StatusOK {
		if up != nil && up.Body != nil {
			_ = up.Body.Close()
		}
		// Fallback to root-level {filename}.tgz (common in static Helm repositories).
		up, err = rt.FetchUpstream(ctx, repo, filename)
		if err != nil {
			return false
		}
	}
	defer up.Body.Close()
	if up.StatusCode != http.StatusOK {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(up.Body, maxChartArchiveBytes))
	if err != nil {
		return false
	}
	if meta, err := ExtractChartMeta(raw); err == nil && meta.Name != "" && meta.Version != "" {
		coord = buildCoord(meta)
	}
	ct := up.ContentType
	if ct == "" {
		ct = "application/gzip"
	}
	if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
		Repository:   repo,
		RelPath:      storedPath,
		ContentType:  ct,
		Body:         bytes.NewReader(raw),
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
	gzr, err := gzip.NewReader(bytes.NewReader(tgzBytes))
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

func parseIndexYAML(raw []byte) map[string][]indexEntry {
	entries := make(map[string][]indexEntry)
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")

	inEntries := false
	chartIndent := -1
	var currentChart string
	var currentEntry *indexEntry
	inURLs := false
	urlsIndent := -1

	flushEntry := func() {
		if currentEntry != nil && currentChart != "" {
			if currentEntry.Name == "" {
				currentEntry.Name = currentChart
			}
			if currentEntry.Version != "" {
				entries[currentChart] = append(entries[currentChart], *currentEntry)
			}
		}
		currentEntry = nil
		inURLs = false
	}

	for _, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := countLeadingSpaces(rawLine)

		if !inEntries {
			if indent == 0 && (trimmed == "entries:" || strings.HasPrefix(trimmed, "entries:")) {
				inEntries = true
			}
			continue
		}
		// Another top-level key ends the entries block.
		if indent == 0 {
			flushEntry()
			break
		}

		if inURLs && indent > urlsIndent && strings.HasPrefix(trimmed, "- ") {
			u := unquoteYAMLScalar(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
			if u != "" && currentEntry != nil {
				currentEntry.URLs = append(currentEntry.URLs, normalizeIndexChartURL(u))
			}
			continue
		}
		if inURLs && indent <= urlsIndent {
			inURLs = false
		}

		// Detect chart name key under entries:
		if (chartIndent == -1 || indent == chartIndent) && !strings.HasPrefix(trimmed, "-") && strings.HasSuffix(trimmed, ":") {
			flushEntry()
			chartIndent = indent
			currentChart = unquoteYAMLScalar(strings.TrimSuffix(trimmed, ":"))
			continue
		}

		if currentChart == "" {
			continue
		}

		// Start of a new entry list item under currentChart
		if strings.HasPrefix(trimmed, "- ") && (currentEntry == nil || indent <= chartIndent+2) {
			flushEntry()
			currentEntry = &indexEntry{Name: currentChart}
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			applyIndexEntryKV(currentEntry, rest, &inURLs, &urlsIndent, indent+2)
			continue
		}

		if currentEntry != nil {
			applyIndexEntryKV(currentEntry, trimmed, &inURLs, &urlsIndent, indent)
		}
	}
	flushEntry()
	return entries
}

func applyIndexEntryKV(e *indexEntry, kv string, inURLs *bool, urlsIndent *int, indent int) {
	colon := strings.IndexByte(kv, ':')
	if colon <= 0 {
		return
	}
	key := strings.TrimSpace(kv[:colon])
	rawVal := strings.TrimSpace(kv[colon+1:])
	val := unquoteYAMLScalar(rawVal)

	switch key {
	case "apiVersion":
		e.APIVersion = val
	case "appVersion":
		e.AppVersion = val
	case "created":
		e.Created = val
	case "description":
		e.Description = val
	case "digest":
		e.Digest = val
	case "name":
		e.Name = val
	case "version":
		e.Version = val
	case "urls":
		if strings.HasPrefix(rawVal, "[") && strings.HasSuffix(rawVal, "]") {
			inner := strings.TrimSpace(rawVal[1 : len(rawVal)-1])
			if inner != "" {
				for _, item := range strings.Split(inner, ",") {
					if u := unquoteYAMLScalar(strings.TrimSpace(item)); u != "" {
						e.URLs = append(e.URLs, normalizeIndexChartURL(u))
					}
				}
			}
		} else {
			*inURLs = true
			*urlsIndent = indent
		}
	}
}

func normalizeIndexChartURL(u string) string {
	base := path.Base(strings.TrimSpace(u))
	if strings.HasSuffix(base, ".tgz") {
		return "charts/" + base
	}
	return u
}

func renderIndexYAML(entries map[string][]indexEntry) []byte {
	var buf bytes.Buffer
	buf.WriteString("apiVersion: v1\n")
	if len(entries) == 0 {
		buf.WriteString("entries: {}\n")
	} else {
		buf.WriteString("entries:\n")
		names := make([]string, 0, len(entries))
		for name := range entries {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			list := make([]indexEntry, len(entries[name]))
			copy(list, entries[name])
			// Sort newest version first (descending semver).
			sort.Slice(list, func(i, j int) bool {
				return compareSemver(list[i].Version, list[j].Version) > 0
			})
			fmt.Fprintf(&buf, "  %s:\n", formatYAMLKey(name))
			for _, e := range list {
				apiVer := e.APIVersion
				if apiVer == "" {
					apiVer = "v2"
				}
				fmt.Fprintf(&buf, "  - apiVersion: %s\n", yamlQuote(apiVer))
				if e.AppVersion != "" {
					fmt.Fprintf(&buf, "    appVersion: %s\n", yamlQuote(e.AppVersion))
				}
				if e.Created != "" {
					fmt.Fprintf(&buf, "    created: %s\n", yamlQuote(e.Created))
				}
				if e.Description != "" {
					fmt.Fprintf(&buf, "    description: %s\n", yamlQuote(e.Description))
				}
				if e.Digest != "" {
					fmt.Fprintf(&buf, "    digest: %s\n", yamlQuote(e.Digest))
				}
				fmt.Fprintf(&buf, "    name: %s\n", yamlQuote(e.Name))
				urls := e.URLs
				if len(urls) == 0 {
					urls = []string{fmt.Sprintf("charts/%s-%s.tgz", e.Name, e.Version)}
				}
				buf.WriteString("    urls:\n")
				for _, u := range urls {
					fmt.Fprintf(&buf, "    - %s\n", u)
				}
				fmt.Fprintf(&buf, "    version: %s\n", yamlQuote(e.Version))
			}
		}
	}
	fmt.Fprintf(&buf, "generated: %s\n", yamlQuote(time.Now().UTC().Format(time.RFC3339)))
	return buf.Bytes()
}

func formatYAMLKey(k string) string {
	if chartNameRe.MatchString(k) {
		return k
	}
	return yamlQuote(k)
}

func yamlQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func unquoteYAMLScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	// Strip inline comment on unquoted value
	if idx := strings.Index(s, " #"); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func countLeadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			n++
		} else if s[i] == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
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

func writeYAML(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "application/x-yaml")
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
