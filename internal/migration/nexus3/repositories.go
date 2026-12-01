package nexus3

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type nexusTopology struct {
	Proxy struct {
		RemoteURL string `json:"remoteUrl"`
	} `json:"proxy"`
	Group struct {
		MemberNames []string `json:"memberNames"`
	} `json:"group"`
}

type nexusRepoDTO struct {
	Name       string        `json:"name"`
	Format     string        `json:"format"`
	Type       string        `json:"type"`
	URL        string        `json:"url"`
	Online     *bool         `json:"online"`
	Attributes nexusTopology `json:"attributes"`
	nexusTopology
}

type nexusProbe struct {
	status  int
	server  string
	version string
}

func (p nexusProbe) ok() bool { return p.status >= 200 && p.status < 300 }

func (d *Driver) probe(ctx context.Context, src domain.MigrationSource, path string, out any) (nexusProbe, error) {
	endpoint := strings.TrimRight(src.BaseURL, "/") + "/service/rest/v1/" + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nexusProbe{}, domain.UpstreamError("build Nexus "+path+" request", err)
	}
	d.applyAuth(req, src)
	resp, err := d.client.Do(req)
	if err != nil {
		return nexusProbe{}, domain.UpstreamError("query Nexus "+path, err)
	}
	defer resp.Body.Close()
	p := nexusProbe{status: resp.StatusCode, server: resp.Header.Get("Server"), version: resp.Header.Get("X-Nexus-Version")}
	if p.version == "" {
		product := strings.Fields(p.server)
		if len(product) > 0 {
			if version, ok := strings.CutPrefix(product[0], "Nexus/"); ok {
				p.version = version
			}
		}
	}
	if !p.ok() {
		return p, domain.UpstreamError(fmt.Sprintf("Nexus %s returned HTTP %d", path, p.status), nil)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return p, domain.UpstreamError("decode Nexus "+path, err)
		}
	}
	return p, nil
}

func (d *Driver) ListRepositories(ctx context.Context, src domain.MigrationSource) ([]spi.RemoteRepository, error) {
	var repositories, settings []nexusRepoDTO
	if _, err := d.probe(ctx, src, "repositories", &repositories); err != nil {
		return nil, err
	}
	p, err := d.probe(ctx, src, "repositorySettings", &settings)
	if err != nil && p.status != http.StatusForbidden && p.status != http.StatusNotFound {
		return nil, err
	}
	repos := mergeRepositories(repositories, settings)
	d.fillMissingTopology(ctx, src, repos)
	return repos, ctx.Err()
}

// Some versions and roles expose topology only through the typed endpoints.
// A failed probe leaves the field unavailable for the provisioning planner.
func (d *Driver) fillMissingTopology(ctx context.Context, src domain.MigrationSource, repos []spi.RemoteRepository) {
	for i := range repos {
		repo := &repos[i]
		if ctx.Err() != nil {
			return
		}
		if !repo.Supported || !((repo.Type == "group" && repo.MemberNames == nil) ||
			(repo.Type == "proxy" && repo.UpstreamURL == "")) {
			continue
		}
		endpoint := "repositories/" + url.PathEscape(nexusRepositoryAPISlug(repo.RawFormat)) +
			"/" + repo.Type + "/" + url.PathEscape(repo.Name)
		var settings nexusRepoDTO
		if _, err := d.probe(ctx, src, endpoint, &settings); err != nil {
			continue
		}
		if settings.Name != "" && settings.Name != repo.Name ||
			settings.Format != "" && normalizeNexusFormat(settings.Format) != repo.Format ||
			settings.Type != "" && !strings.EqualFold(settings.Type, repo.Type) {
			continue
		}
		if repo.Type == "group" {
			repo.MemberNames = settings.Group.MemberNames
			if repo.MemberNames == nil {
				repo.MemberNames = settings.Attributes.Group.MemberNames
			}
		} else {
			repo.UpstreamURL = settings.Proxy.RemoteURL
			if repo.UpstreamURL == "" {
				repo.UpstreamURL = settings.Attributes.Proxy.RemoteURL
			}
		}
	}
}

func mergeRepositories(repositories, settings []nexusRepoDTO) []spi.RemoteRepository {
	byName := make(map[string]nexusRepoDTO, len(settings))
	for _, r := range settings {
		byName[r.Name] = r
	}
	out := make([]spi.RemoteRepository, 0, len(repositories))
	for _, r := range repositories {
		settings, found := byName[r.Name]
		if found {
			if settings.Online != nil {
				r.Online = settings.Online
			}
			if settings.URL != "" {
				r.URL = settings.URL
			}
		}
		remote := spi.RemoteRepository{
			Name: r.Name, Format: normalizeNexusFormat(r.Format), RawFormat: r.Format,
			Type: strings.ToLower(r.Type), URL: r.URL, Online: r.Online == nil || *r.Online,
			UpstreamURL: r.Attributes.Proxy.RemoteURL, MemberNames: r.Attributes.Group.MemberNames,
		}
		if remote.UpstreamURL == "" {
			remote.UpstreamURL = r.Proxy.RemoteURL
		}
		if remote.MemberNames == nil {
			remote.MemberNames = r.Group.MemberNames
		}
		if settings.Proxy.RemoteURL != "" {
			remote.UpstreamURL = settings.Proxy.RemoteURL
		} else if settings.Attributes.Proxy.RemoteURL != "" {
			remote.UpstreamURL = settings.Attributes.Proxy.RemoteURL
		}
		if settings.Group.MemberNames != nil {
			remote.MemberNames = settings.Group.MemberNames
		} else if settings.Attributes.Group.MemberNames != nil {
			remote.MemberNames = settings.Attributes.Group.MemberNames
		}
		remote.Supported = remote.Format != ""
		out = append(out, remote)
	}
	return out
}

var _ spi.MigrationPreflightDriver = (*Driver)(nil)

func (d *Driver) Preflight(ctx context.Context, src domain.MigrationSource) (spi.MigrationPreflightReport, error) {
	report := spi.MigrationPreflightReport{Warnings: []string{}}
	var repositories, settings []nexusRepoDTO
	check := func(path string, out any) bool {
		p, err := d.probe(ctx, src, path, out)
		report.Reachable = report.Reachable || p.status != 0
		if report.Server == "" {
			report.Server = p.server
		}
		if report.Version == "" {
			report.Version = p.version
		}
		if err != nil {
			report.Warnings = append(report.Warnings, err.Error())
		}
		return err == nil
	}
	check("status", nil)
	report.RepositoriesReadable = check("repositories", &repositories)
	report.RepositorySettingsReadable = check("repositorySettings", &settings)
	report.SecurityAPIReadable = check("security/roles", nil)
	if err := ctx.Err(); err != nil {
		return spi.MigrationPreflightReport{}, err
	}
	if !report.RepositoriesReadable {
		return report, nil
	}
	if !report.RepositorySettingsReadable {
		settings = nil
	}
	report.Repositories = mergeRepositories(repositories, settings)
	d.fillMissingTopology(ctx, src, report.Repositories)
	if err := ctx.Err(); err != nil {
		return spi.MigrationPreflightReport{}, err
	}
	for _, repo := range report.Repositories {
		switch repo.Type {
		case "hosted":
			report.HostedCount++
		case "proxy":
			report.ProxyCount++
			if repo.UpstreamURL == "" {
				report.Warnings = append(report.Warnings, "missing upstream URL for proxy "+repo.Name)
			}
		case "group":
			report.GroupCount++
			if repo.MemberNames == nil {
				report.Warnings = append(report.Warnings, "missing member settings for group "+repo.Name)
			}
		default:
			report.OtherTypeCount++
		}
		if repo.Supported {
			report.SupportedCount++
		} else {
			report.UnsupportedCount++
		}
	}
	return report, nil
}
