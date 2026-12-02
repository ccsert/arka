package harbor

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/migration/sourcehttp"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct {
	api      *http.Client
	download *http.Client
}

var (
	_ spi.MigrationSourceDriver      = (*Driver)(nil)
	_ spi.MigrationPreflightDriver   = (*Driver)(nil)
	_ spi.MigrationIncrementalDriver = (*Driver)(nil)
)

func New() *Driver {
	return &Driver{api: sourcehttp.Client(false), download: sourcehttp.Client(true)}
}

func (*Driver) Driver() string      { return "harbor" }
func (*Driver) DisplayName() string { return "Harbor" }

func (d *Driver) get(ctx context.Context, src domain.MigrationSource, endpoint, accept string) (*http.Response, error) {
	req, err := sourcehttp.Request(ctx, endpoint, accept)
	if err != nil {
		return nil, err
	}
	if err := sourcehttp.ApplyAuth(req, src); err != nil {
		return nil, err
	}
	return sourcehttp.Do(d.api, req, "Harbor")
}

func (d *Driver) read(ctx context.Context, src domain.MigrationSource, endpoint, operation string, out any) (int, error) {
	resp, err := d.get(ctx, src, endpoint, "application/json")
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, sourcehttp.Decode(resp, "Harbor "+operation, out)
}

func sourceBase(src domain.MigrationSource) (*url.URL, string, error) {
	u, err := sourcehttp.BaseURL(src.BaseURL)
	if err != nil {
		return nil, "", err
	}
	return u, strings.TrimSuffix(strings.TrimRight(u.String(), "/"), "/api/v2.0"), nil
}

func (d *Driver) check(ctx context.Context, src domain.MigrationSource, base string) (spi.MigrationPreflightReport, error) {
	report := spi.MigrationPreflightReport{Server: d.DisplayName()}
	var health struct {
		Status string `json:"status"`
	}
	api := base + "/api/v2.0"
	status, err := d.read(ctx, src, api+"/health", "health", &health)
	report.Reachable = status != 0
	if err != nil {
		return report, err
	}
	if !strings.EqualFold(health.Status, "healthy") {
		return report, domain.UpstreamError("Harbor reports unhealthy components", nil)
	}
	var info struct {
		Version string `json:"harbor_version"`
	}
	if _, err := d.read(ctx, src, api+"/systeminfo", "system information", &info); err != nil {
		return report, err
	}
	if info.Version == "" {
		return report, domain.UpstreamError("Harbor system information is missing a version", nil)
	}
	report.Version = info.Version
	if src.Username != "" || src.BearerToken != "" {
		status, err := d.read(ctx, src, api+"/users/current", "credential verification", nil)
		// Harbor returns 412 for authenticated non-user identities such as robots.
		if err != nil && status != http.StatusPreconditionFailed {
			return report, err
		}
	}
	return report, nil
}

func (d *Driver) TestConnection(ctx context.Context, src domain.MigrationSource) error {
	_, err := d.Preflight(ctx, src)
	return err
}

func (d *Driver) Preflight(ctx context.Context, src domain.MigrationSource) (spi.MigrationPreflightReport, error) {
	_, base, err := sourceBase(src)
	if err != nil {
		return spi.MigrationPreflightReport{}, err
	}
	report, err := d.check(ctx, src, base)
	if err != nil {
		return report, err
	}
	report.Repositories, report.RepositorySettingsReadable, err = d.projects(ctx, src, base)
	if err != nil {
		return report, err
	}
	report.RepositoriesReadable = true
	if !report.RepositorySettingsReadable {
		report.Warnings = append(report.Warnings, "Harbor omitted valid visibility metadata for some projects; those projects are treated as private")
	}
	report.HostedCount = len(report.Repositories)
	report.SupportedCount = report.HostedCount
	return report, nil
}

type project struct {
	Name     string `json:"name"`
	Metadata struct {
		Public string `json:"public"`
	} `json:"metadata"`
}

func (d *Driver) ListRepositories(ctx context.Context, src domain.MigrationSource) ([]spi.RemoteRepository, error) {
	_, base, err := sourceBase(src)
	if err != nil {
		return nil, err
	}
	repos, _, err := d.projects(ctx, src, base)
	return repos, err
}

func (d *Driver) projects(ctx context.Context, src domain.MigrationSource, base string) ([]spi.RemoteRepository, bool, error) {
	repos := []spi.RemoteRepository{}
	settingsReadable := true
	seen := make(map[string]bool)
	err := walkPages(ctx, d, src, base+"/api/v2.0/projects", nil, func(item project) error {
		if !segment(item.Name) || seen[item.Name] {
			return domain.UpstreamError("invalid or repeated Harbor project name", nil)
		}
		seen[item.Name] = true
		r := spi.RemoteRepository{
			Name: item.Name, Type: "hosted", Format: "oci", RawFormat: "oci",
			URL: base + "/v2/" + url.PathEscape(item.Name), Online: true, Supported: true,
		}
		// Anonymous target access requires explicit evidence that the source
		// project is public. Missing or invalid metadata stays private.
		r.Public = new(item.Metadata.Public == "true")
		if item.Metadata.Public != "true" && item.Metadata.Public != "false" {
			settingsReadable = false
		}
		repos = append(repos, r)
		return nil
	})
	return repos, settingsReadable, err
}

func segment(s string) bool {
	return sourcehttp.ValidPath(s) && !strings.Contains(s, "/")
}

const pageSize = 100

func walkPages[T any](ctx context.Context, d *Driver, src domain.MigrationSource, endpoint string, q url.Values, visit func(T) error) error {
	if q == nil {
		q = make(url.Values)
	}
	q.Set("page_size", strconv.Itoa(pageSize))
	consumed := 0
	for page := 1; page <= 10_000; page++ {
		q.Set("page", strconv.Itoa(page))
		resp, err := d.get(ctx, src, endpoint+"?"+q.Encode(), "application/json")
		if err != nil {
			return err
		}
		total := resp.Header.Get("X-Total-Count")
		var items []T
		if err := sourcehttp.Decode(resp, "Harbor inventory", &items); err != nil {
			return err
		}
		if items == nil || len(items) > pageSize {
			return domain.UpstreamError("invalid Harbor inventory page", nil)
		}
		for _, item := range items {
			if err := visit(item); err != nil {
				return err
			}
		}
		consumed += len(items)
		if total == "" {
			if len(items) < pageSize {
				return nil
			}
		} else {
			count, err := strconv.Atoi(total)
			if err != nil || count < consumed || (count > consumed && len(items) < pageSize) {
				return domain.UpstreamError(fmt.Sprintf("inconsistent Harbor inventory pagination on page %d", page), nil)
			}
			if count == consumed {
				return nil
			}
		}
	}
	return domain.UpstreamError("Harbor inventory exceeded the page limit", nil)
}
