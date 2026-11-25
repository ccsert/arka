package rubygems

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxIndexBytes = 64 << 20
const indexText = "text/plain; charset=utf-8"

type gemRecord struct {
	spec gemspec
	sha  string
}

type catalog map[string][]gemRecord

func localGems(ctx context.Context, rt spi.Runtime, repo domain.Repository, name string) (catalog, error) {
	prefix := "gems/"
	if name != "" {
		prefix += name + "-"
	}
	gems := make(catalog)
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if !strings.HasPrefix(asset.Path, prefix) || !strings.HasSuffix(asset.Path, ".gem") {
			return nil
		}
		loaded, body, err := rt.GetAsset(ctx, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		spec, err := readSpec(body, false)
		body.Close()
		if err != nil {
			return err
		}
		if (name == "" || spec.Name == name) && spec.assetPath() == asset.Path {
			gems[spec.Name] = append(gems[spec.Name], gemRecord{spec, loaded.SHA256})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return gems, nil
}

func renderInfo(records []gemRecord) map[string]string {
	out := make(map[string]string, len(records))
	for _, record := range records {
		id := record.spec.versionID()
		var deps []string
		for _, dep := range record.spec.Dependencies {
			if dep.Type == "runtime" {
				deps = append(deps, dep.Name+":"+strings.Join(dep.Requirements, "&"))
			}
		}
		slices.Sort(deps)
		line := id + " " + strings.Join(deps, ",") + "|checksum:" + record.sha
		if len(record.spec.RequiredRuby) != 0 {
			line += ",ruby:" + strings.Join(record.spec.RequiredRuby, "&")
		}
		out[id] = line
	}
	return out
}

func infoBytes(lines map[string]string) []byte {
	var out strings.Builder
	out.WriteString("---\n")
	for _, key := range slices.Sorted(maps.Keys(lines)) {
		out.WriteString(lines[key] + "\n")
	}
	return []byte(out.String())
}

func serveIndex(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, path string) error {
	if !indexRoute(path) {
		return domain.NotFound("RubyGems metadata not found")
	}
	repos, err := members(r.Context(), rt, req)
	if err != nil {
		return err
	}
	if path == "api/v1/dependencies" || strings.HasPrefix(path, "api/v1/gems/") {
		return serveJSONIndex(w, r, rt, repos, path)
	}
	var body []byte
	if len(repos) == 1 && repos[0].Type == domain.RepoTypeProxy {
		body, err = upstreamIndex(r.Context(), rt, repos[0], path)
	} else {
		body, err = generateIndex(r.Context(), rt, repos, path)
	}
	if err != nil {
		return err
	}
	if strings.HasPrefix(path, "quick/") {
		serveBytes(w, r, "application/octet-stream", body)
		return nil
	}
	if strings.HasSuffix(path, ".gz") {
		serveBytes(w, r, "application/gzip", body)
		return nil
	}
	// Bundler verifies the entire representation after a ranged update.
	digest := sha256.Sum256(body)
	w.Header().Set("Repr-Digest", `sha-256="`+base64.StdEncoding.EncodeToString(digest[:])+`"`)
	serveBytes(w, r, indexText, body)
	return nil
}

func indexRoute(path string) bool {
	switch path {
	case "names", "versions", "specs.4.8.gz", "latest_specs.4.8.gz", "prerelease_specs.4.8.gz", "api/v1/dependencies":
		return true
	}
	if name, ok := strings.CutPrefix(path, "info/"); ok {
		return validName(name)
	}
	if name, ok := strings.CutPrefix(path, "api/v1/gems/"); ok {
		gem, ok := strings.CutSuffix(name, ".json")
		return ok && validName(gem)
	}
	if name, ok := strings.CutPrefix(path, "quick/Marshal.4.8/"); ok {
		_, ok := strings.CutSuffix(name, ".gemspec.rz")
		return ok && validName(name)
	}
	return false
}

func upstreamIndex(ctx context.Context, rt spi.Runtime, repo domain.Repository, path string) ([]byte, error) {
	return spi.ReadProxyAsset(ctx, rt, repo, path, spi.ProxyCacheOptions{Mutable: !strings.HasPrefix(path, "quick/"), MaxBytes: maxIndexBytes})
}

func generateIndex(ctx context.Context, rt spi.Runtime, repos []domain.Repository, path string) ([]byte, error) {
	switch {
	case strings.HasPrefix(path, "info/"):
		lines, original, err := mergedInfo(ctx, rt, repos, strings.TrimPrefix(path, "info/"), nil)
		if err != nil {
			return nil, err
		}
		if len(lines) == 0 {
			return nil, domain.NotFound("gem info not found")
		}
		if original != nil {
			return original, nil
		}
		return infoBytes(lines), nil
	case path == "names":
		return mergedNames(ctx, rt, repos)
	case path == "versions":
		return mergedVersions(ctx, rt, repos)
	case strings.HasPrefix(path, "quick/"):
		fullName := strings.TrimSuffix(strings.TrimPrefix(path, "quick/Marshal.4.8/"), ".gemspec.rz")
		for _, repo := range repos {
			if repo.Type == domain.RepoTypeHosted {
				_, body, err := rt.GetAsset(ctx, repo, "gems/"+fullName+".gem")
				if domain.IsCode(err, domain.ErrCodeNotFound) {
					continue
				}
				if err != nil {
					return nil, err
				}
				spec, err := readSpec(body, false)
				body.Close()
				if err != nil {
					return nil, err
				}
				if spec.assetPath() != "gems/"+fullName+".gem" {
					continue
				}
				return encodeQuickGemspec(spec)
			}
			if repo.Type == domain.RepoTypeProxy {
				raw, err := upstreamIndex(ctx, rt, repo, path)
				if !domain.IsCode(err, domain.ErrCodeNotFound) {
					return raw, err
				}
			}
		}
		return nil, domain.NotFound("quick gemspec not found")
	default:
		return legacyIndex(ctx, rt, repos, path)
	}
}

func mergedInfo(ctx context.Context, rt spi.Runtime, repos []domain.Repository, name string, known map[domain.RepoID]map[string]string) (map[string]string, []byte, error) {
	merged := make(map[string]string)
	var original []byte
	sources := 0
	for _, repo := range repos {
		var lines map[string]string
		var upstream []byte
		if repo.Type == domain.RepoTypeProxy {
			if known != nil && known[repo.ID][name] == "" {
				continue
			}
			raw, err := upstreamIndex(ctx, rt, repo, "info/"+name)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			lines = parseInfo(raw)
			upstream = raw
		} else {
			gems, err := localGems(ctx, rt, repo, name)
			if err != nil {
				return nil, nil, err
			}
			lines = renderInfo(gems[name])
		}
		if len(lines) != 0 {
			sources++
			original = upstream
		}
		for v, line := range lines {
			if _, exists := merged[v]; !exists {
				merged[v] = line
			}
		}
	}
	if sources != 1 {
		original = nil
	}
	return merged, original, nil
}

func indexRows(body []byte) []string {
	rows := strings.Split(string(body), "\n")
	for i, row := range rows {
		if strings.TrimSpace(row) == "---" {
			return rows[i+1:]
		}
	}
	return nil
}

func parseInfo(raw []byte) map[string]string {
	out := make(map[string]string)
	for _, line := range indexRows(raw) {
		version, _, ok := strings.Cut(strings.TrimSuffix(line, "\r"), " ")
		if ok && validName(version) {
			out[version] = strings.TrimSuffix(line, "\r")
		}
	}
	return out
}

func mergedNames(ctx context.Context, rt spi.Runtime, repos []domain.Repository) ([]byte, error) {
	names := make(map[string]bool)
	for _, repo := range repos {
		if repo.Type == domain.RepoTypeProxy {
			raw, err := upstreamIndex(ctx, rt, repo, "names")
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			for _, line := range indexRows(raw) {
				if name := strings.TrimSpace(line); validName(name) {
					names[name] = true
				}
			}
		} else {
			gems, err := localGems(ctx, rt, repo, "")
			if err != nil {
				return nil, err
			}
			for name := range gems {
				names[name] = true
			}
		}
	}
	var out strings.Builder
	out.WriteString("---\n")
	for _, name := range slices.Sorted(maps.Keys(names)) {
		out.WriteString(name + "\n")
	}
	return []byte(out.String()), nil
}

type versionSummary struct {
	versions map[string]bool
	checksum string
	sources  int
}

func proxyVersions(raw []byte) map[string]versionSummary {
	out := make(map[string]versionSummary)
	for _, line := range indexRows(raw) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\r"), " ", 3)
		if len(fields) != 3 || !validName(fields[0]) {
			continue
		}
		row, ok := out[fields[0]]
		if !ok {
			row.versions = make(map[string]bool)
		}
		for _, id := range strings.Split(fields[1], ",") {
			if removed, ok := strings.CutPrefix(id, "-"); ok {
				delete(row.versions, removed)
			} else if validName(id) {
				row.versions[id] = true
			}
		}
		row.checksum = fields[2]
		out[fields[0]] = row
	}
	return out
}

func versionSummaries(gems catalog) map[string]versionSummary {
	rows := make(map[string]versionSummary, len(gems))
	for name, records := range gems {
		lines := renderInfo(records)
		versions := make(map[string]bool, len(lines))
		for version := range lines {
			versions[version] = true
		}
		rows[name] = versionSummary{versions: versions, checksum: fmt.Sprintf("%x", md5.Sum(infoBytes(lines)))}
	}
	return rows
}

func mergedVersions(ctx context.Context, rt spi.Runtime, repos []domain.Repository) ([]byte, error) {
	known := make(map[domain.RepoID]map[string]string)
	all := make(map[string]versionSummary)
	for _, repo := range repos {
		var rows map[string]versionSummary
		if repo.Type == domain.RepoTypeProxy {
			raw, err := upstreamIndex(ctx, rt, repo, "versions")
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			rows = proxyVersions(raw)
			known[repo.ID] = make(map[string]string)
			for name, row := range rows {
				known[repo.ID][name] = row.checksum
			}
		} else {
			gems, err := localGems(ctx, rt, repo, "")
			if err != nil {
				return nil, err
			}
			rows = versionSummaries(gems)
		}
		for name, row := range rows {
			if len(row.versions) == 0 {
				continue
			}
			existing := all[name]
			row.sources = existing.sources + 1
			all[name] = row
		}
	}
	for name, row := range all {
		if row.sources <= 1 {
			continue
		}
		lines, original, err := mergedInfo(ctx, rt, repos, name, known)
		if err != nil {
			return nil, err
		}
		row.versions = make(map[string]bool, len(lines))
		for v := range lines {
			row.versions[v] = true
		}
		if original == nil {
			original = infoBytes(lines)
		}
		row.checksum = fmt.Sprintf("%x", md5.Sum(original))
		all[name] = row
	}
	return renderVersions(all), nil
}

func renderVersions(all map[string]versionSummary) []byte {
	var out strings.Builder
	// A fixed generation date keeps the representation stable between writes.
	out.WriteString("created_at: 1970-01-01T00:00:00Z\n---\n")
	for _, name := range slices.Sorted(maps.Keys(all)) {
		row := all[name]
		versions := slices.Sorted(maps.Keys(row.versions))
		if len(versions) > 0 {
			fmt.Fprintf(&out, "%s %s %s\n", name, strings.Join(versions, ","), row.checksum)
		}
	}
	return []byte(out.String())
}

var versionSegment = regexp.MustCompile(`[0-9]+|[A-Za-z]+`)

func compareVersion(a, b string) int {
	partsA, partsB := versionSegment.FindAllString(a, -1), versionSegment.FindAllString(b, -1)
	for i := 0; i < max(len(partsA), len(partsB)); i++ {
		x, y := "0", "0"
		if i < len(partsA) {
			x = partsA[i]
		}
		if i < len(partsB) {
			y = partsB[i]
		}
		dx, dy := x[0] <= '9', y[0] <= '9'
		if dx != dy {
			if dx {
				return 1
			}
			return -1
		}
		if dx {
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")
			if len(x) != len(y) {
				return len(x) - len(y)
			}
		}
		if cmp := strings.Compare(x, y); cmp != 0 {
			return cmp
		}
	}
	return 0
}

func legacyRows(gems catalog, path string) []legacySpec {
	var rows []legacySpec
	for _, records := range gems {
		for _, record := range records {
			version := record.spec.Version
			pre := strings.ContainsAny(version, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
			if pre != (path == "prerelease_specs.4.8.gz") {
				continue
			}
			rows = append(rows, legacySpec{record.spec.Name, version, record.spec.Platform})
		}
	}
	return rows
}

func sortedLegacy(all map[legacySpec]bool, path string) []legacySpec {
	selected := all
	if path == "latest_specs.4.8.gz" {
		latest := make(map[[2]string]legacySpec)
		for row := range all {
			key := [2]string{row.name, row.platform}
			old, exists := latest[key]
			cmp := compareVersion(row.version, old.version)
			if !exists || cmp > 0 || (cmp == 0 && row.version > old.version) {
				latest[key] = row
			}
		}
		selected = make(map[legacySpec]bool, len(latest))
		for _, row := range latest {
			selected[row] = true
		}
	}
	rows := slices.Collect(maps.Keys(selected))
	slices.SortFunc(rows, func(a, b legacySpec) int {
		if cmp := strings.Compare(a.name, b.name); cmp != 0 {
			return cmp
		}
		if cmp := compareVersion(a.version, b.version); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.version, b.version); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.platform, b.platform)
	})
	return rows
}

func legacyIndex(ctx context.Context, rt spi.Runtime, repos []domain.Repository, path string) ([]byte, error) {
	all := make(map[legacySpec]bool)
	for _, repo := range repos {
		var rows []legacySpec
		if repo.Type == domain.RepoTypeProxy {
			raw, err := upstreamIndex(ctx, rt, repo, path)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			rows, err = decodeSpecs(raw)
			if err != nil {
				return nil, domain.UpstreamError("invalid RubyGems legacy specs", err)
			}
		} else {
			gems, err := localGems(ctx, rt, repo, "")
			if err != nil {
				return nil, err
			}
			rows = legacyRows(gems, path)
		}
		for _, row := range rows {
			all[row] = true
		}
	}
	return encodeSpecs(sortedLegacy(all, path))
}

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	var result spi.ReindexResult
	if repo.Type != domain.RepoTypeHosted {
		return result, domain.InvalidState("RubyGems reindex requires a hosted repository")
	}
	gems, err := localGems(ctx, rt, repo, "")
	if err != nil {
		return result, err
	}
	for _, records := range gems {
		result.ArtifactsIndexed += int64(len(records))
	}
	var names strings.Builder
	names.WriteString("---\n")
	for _, name := range slices.Sorted(maps.Keys(gems)) {
		names.WriteString(name + "\n")
	}
	versions := renderVersions(versionSummaries(gems))
	stable := make(map[legacySpec]bool)
	for _, spec := range legacyRows(gems, "specs.4.8.gz") {
		stable[spec] = true
	}
	for _, path := range []string{"versions", "names", "specs.4.8.gz", "latest_specs.4.8.gz"} {
		contentType := indexText
		var body []byte
		switch path {
		case "names":
			body = []byte(names.String())
		case "versions":
			body = versions
		default:
			contentType = "application/gzip"
			body, err = encodeSpecs(sortedLegacy(stable, path))
			if err != nil {
				return result, err
			}
		}
		_, err = rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: path, ContentType: contentType, Body: bytes.NewReader(body)})
		if err != nil {
			return result, err
		}
		result.MetadataUpdated++
	}
	return result, nil
}
