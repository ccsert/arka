package artifactory

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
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

func (*Driver) Driver() string      { return "artifactory" }
func (*Driver) DisplayName() string { return "JFrog Artifactory" }

func (d *Driver) get(ctx context.Context, src domain.MigrationSource, c *http.Client, endpoint, accept string) (*http.Response, error) {
	req, err := sourcehttp.Request(ctx, endpoint, accept)
	if err != nil {
		return nil, err
	}
	if err := sourcehttp.ApplyAuth(req, src); err != nil {
		return nil, err
	}
	// A password without a username uses the existing encrypted password slot
	// for an Artifactory API key. An explicit bearer token takes precedence.
	if src.BearerToken == "" && src.Username == "" && src.Password != "" {
		if err := sourcehttp.RequireSecureCredentials(req.URL); err != nil {
			return nil, err
		}
		req.Header.Set("X-JFrog-Art-Api", src.Password)
	}
	return sourcehttp.Do(c, req, "Artifactory")
}

func (d *Driver) read(ctx context.Context, src domain.MigrationSource, endpoint, operation string, out any) (int, error) {
	resp, err := d.get(ctx, src, d.api, endpoint, "application/json")
	if err != nil {
		return 0, err
	}
	return resp.StatusCode, sourcehttp.Decode(resp, "Artifactory "+operation, out)
}

func (d *Driver) ping(ctx context.Context, src domain.MigrationSource) (string, bool, error) {
	u, err := sourcehttp.BaseURL(src.BaseURL)
	if err != nil {
		return "", false, err
	}
	base := strings.TrimRight(u.String(), "/")
	if strings.HasSuffix(base, "/artifactory") {
		status, err := d.readPing(ctx, src, base)
		return base, status != 0, err
	}
	// Standard JFrog installations use /artifactory. A reverse proxy may
	// instead mount Artifactory directly at the configured path.
	preferred := base + "/artifactory"
	status, err := d.readPing(ctx, src, preferred)
	if status == http.StatusNotFound {
		fallback, err := d.readPing(ctx, src, base)
		return base, fallback != 0 || status != 0, err
	}
	return preferred, status != 0, err
}

func (d *Driver) readPing(ctx context.Context, src domain.MigrationSource, base string) (int, error) {
	resp, err := d.get(ctx, src, d.api, base+"/api/system/ping", "text/plain")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if err := sourcehttp.Complete(resp, "Artifactory ping"); err != nil {
		return resp.StatusCode, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil || strings.TrimSpace(string(body)) != "OK" {
		return resp.StatusCode, domain.UpstreamError("Artifactory ping did not return OK", err)
	}
	return resp.StatusCode, nil
}

func (d *Driver) TestConnection(ctx context.Context, src domain.MigrationSource) error {
	base, _, err := d.ping(ctx, src)
	if err != nil {
		return err
	}
	_, err = d.repositories(ctx, src, base)
	return err
}

type repository struct {
	Key          string   `json:"key"`
	Type         string   `json:"type"`
	PackageType  string   `json:"packageType"`
	Layout       string   `json:"repoLayoutRef"`
	URL          string   `json:"url"`
	Repositories []string `json:"repositories"`
	BlackedOut   bool     `json:"blackedOut"`
}

func (d *Driver) repositories(ctx context.Context, src domain.MigrationSource, base string) ([]repository, error) {
	var rows []repository
	_, err := d.read(ctx, src, base+"/api/repositories", "repositories", &rows)
	if err == nil && rows == nil {
		err = domain.UpstreamError("Artifactory repository inventory is missing", nil)
	}
	return rows, err
}

func (d *Driver) discover(ctx context.Context, src domain.MigrationSource, base string) ([]spi.RemoteRepository, bool, []string, error) {
	rows, err := d.repositories(ctx, src, base)
	if err != nil {
		return nil, false, nil, err
	}
	repos := make([]spi.RemoteRepository, 0, len(rows))
	settingsReadable := true
	var warnings []string
	for _, row := range rows {
		if !sourcehttp.ValidPath(row.Key) || strings.Contains(row.Key, "/") {
			return nil, false, nil, domain.UpstreamError("invalid Artifactory repository key", nil)
		}
		r := spi.RemoteRepository{
			Name: row.Key, RawFormat: row.PackageType, Format: normalizeFormat(row.PackageType, row.Layout),
			URL: base + "/" + url.PathEscape(row.Key), Online: true,
		}
		// The repository inventory does not establish anonymous readability
		// when it was fetched using source credentials.
		if src.Username != "" || src.Password != "" || src.BearerToken != "" {
			r.Public = new(false)
		}
		switch strings.ToLower(row.Type) {
		case "local":
			r.Type = string(domain.RepoTypeHosted)
		case "remote":
			r.Type = string(domain.RepoTypeProxy)
		case "virtual":
			r.Type = string(domain.RepoTypeGroup)
		default:
			r.Type = strings.ToLower(row.Type)
			r.Format = ""
		}
		needsIvyLayout := isIvy(row.PackageType) && row.Layout == "" &&
			(r.Type == "hosted" || r.Type == "proxy" || r.Type == "group")
		if needsIvyLayout || (r.Format != "" && (r.Type == "proxy" || r.Type == "group")) {
			var detail repository
			status, err := d.read(ctx, src, base+"/api/repositories/"+url.PathEscape(row.Key), "repository settings", &detail)
			switch {
			case status == http.StatusForbidden || status == http.StatusNotFound:
				settingsReadable = false
				warnings = append(warnings, "repository settings unavailable for "+r.Name)
				if r.Type == "proxy" && row.URL != r.URL {
					r.UpstreamURL = safeUpstream(row.URL)
				}
			case err != nil:
				return nil, false, nil, err
			default:
				r.Online = !detail.BlackedOut
				if needsIvyLayout {
					r.Format = normalizeFormat(row.PackageType, detail.Layout)
				}
				if r.Type == "proxy" {
					r.UpstreamURL = safeUpstream(detail.URL)
				} else if r.Type == "group" {
					r.MemberNames = detail.Repositories
				}
			}
			if (r.Type == "proxy" && r.UpstreamURL == "") || (r.Type == "group" && r.MemberNames == nil) {
				settingsReadable = false
			}
		}
		r.Supported = r.Format != ""
		if !r.Supported {
			r.Unsupported = fmt.Sprintf("unsupported Artifactory repository type %q or package type %q", row.Type, row.PackageType)
			if isIvy(row.PackageType) && (r.Type == "hosted" || r.Type == "proxy" || r.Type == "group") {
				r.Unsupported = "Artifactory Ivy requires the maven-2-default repository layout"
			}
			warnings = append(warnings, r.Name+": "+r.Unsupported)
		}
		repos = append(repos, r)
	}
	return repos, settingsReadable, warnings, nil
}

func safeUpstream(raw string) string {
	u, err := sourcehttp.BaseURL(raw)
	if err != nil {
		return ""
	}
	return u.String()
}

func (d *Driver) ListRepositories(ctx context.Context, src domain.MigrationSource) ([]spi.RemoteRepository, error) {
	base, _, err := d.ping(ctx, src)
	if err != nil {
		return nil, err
	}
	repos, _, _, err := d.discover(ctx, src, base)
	return repos, err
}

func (d *Driver) Preflight(ctx context.Context, src domain.MigrationSource) (spi.MigrationPreflightReport, error) {
	base, reachable, err := d.ping(ctx, src)
	report := spi.MigrationPreflightReport{Server: d.DisplayName(), Reachable: reachable}
	if err != nil {
		return report, err
	}
	var version struct {
		Version string `json:"version"`
	}
	if _, err := d.read(ctx, src, base+"/api/system/version", "version", &version); err != nil {
		return report, err
	}
	if version.Version == "" {
		return report, domain.UpstreamError("Artifactory version response is missing a version", nil)
	}
	report.Version = version.Version
	report.Repositories, report.RepositorySettingsReadable, report.Warnings, err = d.discover(ctx, src, base)
	if err != nil {
		return report, err
	}
	report.RepositoriesReadable = true
	for _, r := range report.Repositories {
		switch r.Type {
		case "hosted":
			report.HostedCount++
		case "proxy":
			report.ProxyCount++
		case "group":
			report.GroupCount++
		default:
			report.OtherTypeCount++
		}
		if r.Supported {
			report.SupportedCount++
		} else {
			report.UnsupportedCount++
		}
	}
	return report, nil
}

func isIvy(raw string) bool {
	return strings.EqualFold(strings.TrimSpace(raw), "ivy")
}

func normalizeFormat(raw, layout string) string {
	switch format := strings.ToLower(strings.TrimSpace(raw)); format {
	case "ivy":
		if layout == "maven-2-default" {
			return "maven"
		}
		return ""
	case "maven", "gradle", "sbt":
		return "maven"
	case "docker", "oci":
		return "oci"
	case "debian", "apt":
		return "apt"
	case "gems", "rubygems":
		return "rubygems"
	case "generic", "raw":
		return "raw"
	case "npm", "pypi", "go", "cargo", "helm", "nuget", "rpm", "composer", "conan", "alpine", "conda",
		"terraform", "pub", "swift", "cocoapods", "cran", "ansible", "hex", "huggingface", "gitlfs", "ohpm":
		return format
	default:
		return ""
	}
}
