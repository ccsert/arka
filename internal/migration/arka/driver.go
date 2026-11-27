package arka

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

const assetPageSize = 200

type Driver struct {
	httpClient *http.Client
}

var (
	_ spi.MigrationSourceDriver    = (*Driver)(nil)
	_ spi.MigrationPreflightDriver = (*Driver)(nil)
)

func New() *Driver {
	return &Driver{httpClient: &http.Client{Timeout: 60 * time.Second}}
}

func (*Driver) Driver() string      { return "arka" }
func (*Driver) DisplayName() string { return "Arka Remote Registry" }

func (d *Driver) TestConnection(ctx context.Context, src domain.MigrationSource) error {
	c, err := d.client(src)
	if err != nil {
		return err
	}
	health, err := c.GetHealth(ctx)
	if err != nil || health.Status != "ok" {
		return domain.UpstreamError("check Arka source health", err)
	}
	if src.Username == "" && src.BearerToken == "" {
		return nil
	}
	if err := login(ctx, c, src); err != nil {
		return err
	}
	principal, err := c.GetCurrentPrincipal(ctx)
	if err != nil || !principal.Authenticated {
		return domain.UpstreamError("Arka source did not authenticate the configured credentials", err)
	}
	return nil
}

func (d *Driver) Preflight(ctx context.Context, src domain.MigrationSource) (spi.MigrationPreflightReport, error) {
	report := spi.MigrationPreflightReport{Server: "Arka"}
	c, err := d.client(src)
	if err != nil {
		return report, err
	}
	if err := login(ctx, c, src); err != nil {
		return report, err
	}
	ready, err := c.GetReadiness(ctx)
	if err != nil {
		return report, domain.UpstreamError("check Arka source readiness", err)
	}
	if ready.Status != "ready" {
		return report, domain.UpstreamError("Arka source is not ready", nil)
	}
	report.Reachable, report.Version = true, ready.Version
	repos, err := listRepositories(ctx, c)
	if err != nil {
		return report, err
	}
	report.RepositoriesReadable = true
	report.Repositories, err = mapRepositories(c.BaseURL, repos)
	if err != nil {
		return report, err
	}
	report.RepositorySettingsReadable = true
	if _, err := c.ListFormats(ctx); err != nil {
		return report, domain.UpstreamError("list Arka source formats", err)
	}
	for _, repo := range report.Repositories {
		switch domain.RepoType(repo.Type) {
		case domain.RepoTypeHosted:
			report.HostedCount++
		case domain.RepoTypeProxy:
			report.ProxyCount++
		case domain.RepoTypeGroup:
			report.GroupCount++
		default:
			report.OtherTypeCount++
		}
	}
	return report, nil
}

func (d *Driver) ListRepositories(ctx context.Context, src domain.MigrationSource) ([]spi.RemoteRepository, error) {
	c, err := d.authenticatedClient(ctx, src)
	if err != nil {
		return nil, err
	}
	items, err := listRepositories(ctx, c)
	if err != nil {
		return nil, err
	}
	return mapRepositories(c.BaseURL, items)
}

func listRepositories(ctx context.Context, c *client.Client) ([]api.Repository, error) {
	out, err := c.ListRepositories(ctx, nil)
	if err != nil {
		return nil, domain.UpstreamError("list Arka source repositories", err)
	}
	return out.Items, nil
}

func mapRepositories(base string, items []api.Repository) ([]spi.RemoteRepository, error) {
	names := make(map[string]string, len(items))
	for _, repo := range items {
		names[repo.ID] = repo.Name
	}
	result := make([]spi.RemoteRepository, 0, len(items))
	for _, repo := range items {
		endpoint := repo.EndpointURL
		if u, err := url.Parse(endpoint); err != nil || !u.IsAbs() {
			endpoint = base + spi.AssetDownloadPath(domain.Repository{Name: repo.Name}, domain.Asset{})
		}
		remote := spi.RemoteRepository{
			Name: repo.Name, Format: repo.Format, RawFormat: repo.Format,
			Type: repo.Type, URL: endpoint, Online: repo.Online,
		}
		switch domain.RepoType(repo.Type) {
		case domain.RepoTypeProxy:
			if repo.Upstream == nil || repo.Upstream.URL == "" {
				return nil, domain.UpstreamError(fmt.Sprintf("Arka source proxy %q has no upstream URL", repo.Name), nil)
			}
			remote.UpstreamURL = repo.Upstream.URL
		case domain.RepoTypeGroup:
			remote.MemberNames = make([]string, 0, len(repo.MemberIDs))
			for _, id := range repo.MemberIDs {
				name, ok := names[id]
				if !ok {
					return nil, domain.UpstreamError(fmt.Sprintf("Arka source group %q has an unreadable member", repo.Name), nil)
				}
				remote.MemberNames = append(remote.MemberNames, name)
			}
		}
		result = append(result, remote)
	}
	return result, nil
}

func (d *Driver) ListAssets(ctx context.Context, src domain.MigrationSource, remoteRepo, continuationToken string) (spi.RemoteAssetPage, error) {
	offset := 0
	if continuationToken != "" {
		var err error
		offset, err = strconv.Atoi(continuationToken)
		if err != nil || offset < 0 || strconv.Itoa(offset) != continuationToken {
			return spi.RemoteAssetPage{}, domain.InvalidInput("invalid Arka asset continuation token")
		}
	}
	c, err := d.authenticatedClient(ctx, src)
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}
	repos, err := listRepositories(ctx, c)
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}
	for _, repo := range repos {
		if repo.Name == remoteRepo {
			return listAssets(ctx, c, repo, offset)
		}
	}
	return spi.RemoteAssetPage{}, domain.NotFound("Arka source repository not found")
}

func listAssets(ctx context.Context, c *client.Client, repo api.Repository, offset int) (spi.RemoteAssetPage, error) {
	out, err := c.ListRepositoryAssets(ctx, repo.ID, &client.ListRepositoryAssetsParams{Limit: new(assetPageSize), Offset: &offset})
	if err != nil {
		return spi.RemoteAssetPage{}, domain.UpstreamError("list Arka source assets", err)
	}
	page := spi.RemoteAssetPage{Items: make([]spi.RemoteAsset, 0, len(out.Items))}
	for _, asset := range out.Items {
		// Asset URLs can advertise an external hostname. Use the configured source route.
		downloadURL := spi.AssetDownloadURL(c.BaseURL, domain.Repository{Name: repo.Name}, domain.Asset{Path: asset.Path})
		page.Items = append(page.Items, spi.RemoteAsset{
			Path: asset.Path, DownloadURL: downloadURL, ContentType: asset.ContentType,
			SizeBytes: asset.SizeBytes, SHA256: asset.SHA256, SHA1: asset.SHA1, MD5: asset.MD5,
		})
	}
	if consumed := int64(len(out.Items)); int64(offset) < out.Total-consumed {
		if consumed == 0 {
			return spi.RemoteAssetPage{}, domain.UpstreamError("Arka source asset pagination returned an empty page before the end", nil)
		}
		page.ContinuationToken = strconv.FormatInt(int64(offset)+consumed, 10)
	}
	return page, nil
}

func (d *Driver) DownloadAsset(ctx context.Context, src domain.MigrationSource, asset spi.RemoteAsset) (io.ReadCloser, string, error) {
	base, err := sourceURL(src.BaseURL)
	if err != nil {
		return nil, "", err
	}
	download, err := base.Parse(asset.DownloadURL)
	if err != nil || download.User != nil || !sameOrigin(base, download) {
		return nil, "", domain.InvalidInput("asset download URL must use the Arka source origin")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, download.String(), nil)
	if err != nil {
		return nil, "", domain.UpstreamError("build Arka source asset request", err)
	}
	if src.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+src.BearerToken)
	} else if src.Username != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	resp, err := d.redirectClient(base, true).Do(req)
	if err != nil {
		return nil, "", domain.UpstreamError("download Arka source asset", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", domain.UpstreamError(fmt.Sprintf("Arka source asset returned HTTP %d", resp.StatusCode), nil)
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}

func (d *Driver) client(src domain.MigrationSource) (*client.Client, error) {
	base, err := sourceURL(src.BaseURL)
	if err != nil {
		return nil, err
	}
	c := client.New(base.String(), "")
	c.HTTPClient = d.redirectClient(base, false)
	return c, nil
}

func (d *Driver) authenticatedClient(ctx context.Context, src domain.MigrationSource) (*client.Client, error) {
	c, err := d.client(src)
	if err != nil {
		return nil, err
	}
	return c, login(ctx, c, src)
}

func login(ctx context.Context, c *client.Client, src domain.MigrationSource) error {
	if src.BearerToken != "" {
		c.Token = src.BearerToken
	} else if src.Username != "" {
		session, err := c.Login(ctx, api.LoginRequest{Username: src.Username, Password: src.Password})
		if err != nil || session.Token == "" {
			return domain.UpstreamError("log in to Arka source", err)
		}
		c.Token = session.Token
	}
	return nil
}

func sourceURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, domain.InvalidInput("Arka source must be an HTTP or HTTPS base URL")
	}
	return u, nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

func (d *Driver) redirectClient(base *url.URL, allowDownloadRedirect bool) *http.Client {
	c := *d.httpClient
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || req.URL.User != nil {
			return http.ErrUseLastResponse
		}
		if !sameOrigin(base, req.URL) {
			if !allowDownloadRedirect || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
				return http.ErrUseLastResponse
			}
			// Arka can redirect to a presigned object URL on another origin.
			req.Header.Del("Authorization")
		}
		return nil
	}
	return &c
}
