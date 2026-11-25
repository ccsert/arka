package rubygems

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type dependencyVersion struct {
	Name         string      `json:"name"`
	Number       string      `json:"number"`
	Platform     string      `json:"platform"`
	Dependencies [][2]string `json:"dependencies"`
}

func serveJSONIndex(w http.ResponseWriter, r *http.Request, rt spi.Runtime, repos []domain.Repository, path string) error {
	if path == "api/v1/dependencies" {
		names := strings.Split(r.URL.Query().Get("gems"), ",")
		if len(names) > 100 {
			return domain.InvalidInput("too many gem names")
		}
		seen := make(map[string]bool)
		out := make([]dependencyVersion, 0)
		for _, name := range names {
			if name == "" || seen[name] {
				continue
			}
			if !validName(name) {
				return domain.InvalidInput("invalid gem name")
			}
			seen[name] = true
			rows, err := dependenciesFor(r.Context(), rt, repos, name)
			if err != nil {
				return err
			}
			out = append(out, rows...)
		}
		return serveJSON(w, r, out)
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "api/v1/gems/"), ".json")
	for _, repo := range repos {
		if repo.Type == domain.RepoTypeProxy {
			raw, err := upstreamIndex(r.Context(), rt, repo, path)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			serveBytes(w, r, "application/json", raw)
			return nil
		}
		gems, err := localGems(r.Context(), rt, repo, name)
		if err != nil {
			return err
		}
		records := gems[name]
		if len(records) == 0 {
			continue
		}
		slices.SortStableFunc(records, func(a, b gemRecord) int {
			return compareVersion(b.spec.Version, a.spec.Version)
		})
		latest := records[0]
		for _, record := range records {
			if !strings.ContainsAny(record.spec.Version, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
				latest = record
				break
			}
		}
		return serveJSON(w, r, struct {
			Name      string                  `json:"name"`
			Version   string                  `json:"version"`
			Platform  string                  `json:"platform"`
			Info      string                  `json:"info"`
			Authors   string                  `json:"authors"`
			SHA       string                  `json:"sha"`
			Requires  string                  `json:"ruby_version"`
			DependsOn map[string][]dependency `json:"dependencies"`
		}{latest.spec.Name, latest.spec.Version, latest.spec.Platform, latest.spec.Summary,
			strings.Join(latest.spec.Authors, ", "), latest.sha, strings.Join(latest.spec.RequiredRuby, ", "),
			groupDependencies(latest.spec.Dependencies)})
	}
	return domain.NotFound("gem not found")
}

func groupDependencies(deps []dependency) map[string][]dependency {
	out := map[string][]dependency{"runtime": {}, "development": {}}
	for _, dep := range deps {
		out[dep.Type] = append(out[dep.Type], dep)
	}
	return out
}

func dependenciesFor(ctx context.Context, rt spi.Runtime, repos []domain.Repository, name string) ([]dependencyVersion, error) {
	if len(repos) == 1 && repos[0].Type == domain.RepoTypeProxy {
		cachePath := "api/v1/dependencies/" + name + ".json"
		raw, err := spi.ReadProxyAsset(ctx, rt, repos[0], cachePath, spi.ProxyCacheOptions{Mutable: true, MaxBytes: maxIndexBytes,
			UpstreamPaths: []string{"api/v1/dependencies?gems=" + url.QueryEscape(name)}})
		if err == nil {
			var results []dependencyVersion
			if json.Unmarshal(raw, &results) == nil {
				return results, nil
			}
			// The historical endpoint also returns Marshal. Compact Index can
			// supply equivalent runtime requirements when JSON is unavailable.
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil, err
		}
	}
	lines, _, err := mergedInfo(ctx, rt, repos, name, nil)
	if err != nil {
		return nil, err
	}
	var out []dependencyVersion
	for _, line := range indexRows(infoBytes(lines)) {
		id, rest, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		version, platform, _ := strings.Cut(id, "-")
		if platform == "" {
			platform = "ruby"
		}
		deps, _, _ := strings.Cut(rest, "|")
		row := dependencyVersion{Name: name, Number: version, Platform: platform, Dependencies: [][2]string{}}
		for _, field := range strings.Split(deps, ",") {
			if dep, req, ok := strings.Cut(field, ":"); ok {
				row.Dependencies = append(row.Dependencies, [2]string{dep, strings.ReplaceAll(req, "&", ", ")})
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func serveJSON(w http.ResponseWriter, r *http.Request, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	serveBytes(w, r, "application/json", body)
	return nil
}
