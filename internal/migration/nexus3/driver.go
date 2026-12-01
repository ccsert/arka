package nexus3

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Driver implements spi.MigrationSourceDriver for Sonatype Nexus Repository Manager 3 (REST API v1).
type Driver struct {
	client *http.Client
}

var _ spi.MigrationSourceDriver = (*Driver)(nil)

func New() *Driver {
	return &Driver{
		client: &http.Client{Timeout: 2 * time.Minute, CheckRedirect: checkNexusRedirect},
	}
}

func checkNexusRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("Nexus exceeded the redirect limit")
	}
	if !sameOrigin(req.URL, via[0].URL) {
		req.Header.Del("Authorization")
		req.Header.Del("Referer")
	}
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

func (d *Driver) Driver() string      { return "nexus3" }
func (d *Driver) DisplayName() string { return "Sonatype Nexus Repository 3" }

func (d *Driver) applyAuth(req *http.Request, src domain.MigrationSource) {
	if src.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+src.BearerToken)
	} else if src.Username != "" {
		req.SetBasicAuth(src.Username, src.Password)
	}
	req.Header.Set("Accept", "application/json")
}

func (d *Driver) TestConnection(ctx context.Context, src domain.MigrationSource) error {
	probe, err := d.probe(ctx, src, "status", nil)
	// Some hardened Nexus deployments hide the status endpoint.
	if probe.status == http.StatusNotFound || probe.status == http.StatusForbidden {
		var repositories []nexusRepoDTO
		_, err = d.probe(ctx, src, "repositories", &repositories)
	}
	return err
}

type nexusAssetsResponse struct {
	Items []struct {
		DownloadURL  string     `json:"downloadUrl"`
		Path         string     `json:"path"`
		Format       string     `json:"format"`
		ContentType  string     `json:"contentType"`
		FileSize     *int64     `json:"fileSize"`
		LastModified *time.Time `json:"lastModified"`
		Repository   string     `json:"repository"`
		Checksum     struct {
			SHA256 string `json:"sha256"`
			SHA1   string `json:"sha1"`
			MD5    string `json:"md5"`
		} `json:"checksum"`
	} `json:"items"`
	ContinuationToken json.RawMessage `json:"continuationToken"`
}

func (d *Driver) ListAssets(ctx context.Context, src domain.MigrationSource, remoteRepo string, continuationToken string) (spi.RemoteAssetPage, error) {
	q := url.Values{}
	q.Set("repository", remoteRepo)
	if continuationToken != "" {
		q.Set("continuationToken", continuationToken)
	}
	endpoint := strings.TrimRight(src.BaseURL, "/") + "/service/rest/v1/assets?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return spi.RemoteAssetPage{}, domain.UpstreamError("build nexus3 assets request", err)
	}
	d.applyAuth(req, src)

	resp, err := d.client.Do(req)
	if err != nil {
		return spi.RemoteAssetPage{}, domain.UpstreamError("list nexus3 assets", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return spi.RemoteAssetPage{}, domain.UpstreamError(fmt.Sprintf("nexus3 assets returned HTTP %d", resp.StatusCode), nil)
	}

	var payload nexusAssetsResponse
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(&payload); err != nil {
		return spi.RemoteAssetPage{}, domain.UpstreamError("decode nexus3 assets page", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return spi.RemoteAssetPage{}, domain.UpstreamError("nexus3 assets page contains trailing content", err)
	}
	var next string
	if len(payload.ContinuationToken) == 0 {
		return spi.RemoteAssetPage{InventoryMissing: true}, domain.UpstreamError("source asset page is missing its continuationToken field", nil)
	}
	if err := json.Unmarshal(payload.ContinuationToken, &next); err != nil {
		return spi.RemoteAssetPage{}, domain.UpstreamError("decode nexus3 continuationToken", err)
	}
	if payload.Items == nil {
		return spi.RemoteAssetPage{InventoryMissing: true}, domain.UpstreamError("source asset page is missing its item list", nil)
	}

	items := make([]spi.RemoteAsset, 0, len(payload.Items))
	for _, it := range payload.Items {
		if it.Repository != "" && it.Repository != remoteRepo {
			return spi.RemoteAssetPage{}, domain.UpstreamError("nexus3 asset page includes an asset from a different repository", nil)
		}
		var size int64
		if it.FileSize != nil {
			size = *it.FileSize
		}
		items = append(items, spi.RemoteAsset{
			Path:         strings.TrimLeft(it.Path, "/"),
			ModifiedAt:   it.LastModified,
			DownloadURL:  it.DownloadURL,
			SourceFormat: it.Format,
			ContentType:  it.ContentType,
			SizeBytes:    size,
			SizeKnown:    it.FileSize != nil,
			SHA256:       it.Checksum.SHA256,
			SHA1:         it.Checksum.SHA1,
			MD5:          it.Checksum.MD5,
		})
	}
	return spi.RemoteAssetPage{
		Items:             items,
		ContinuationToken: next,
	}, nil
}

func (d *Driver) DownloadAsset(ctx context.Context, src domain.MigrationSource, asset spi.RemoteAsset) (io.ReadCloser, string, error) {
	if asset.DownloadURL == "" {
		return nil, "", domain.InvalidInput("nexus3 asset missing downloadUrl")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.DownloadURL, nil)
	if err != nil {
		return nil, "", domain.UpstreamError("invalid nexus3 asset download URL", nil)
	}
	if req.URL.User != nil {
		return nil, "", domain.UpstreamError("nexus3 download URL contains embedded credentials", nil)
	}
	base, err := url.Parse(src.BaseURL)
	if err != nil {
		return nil, "", domain.UpstreamError("invalid nexus3 source base URL", nil)
	}
	if sameOrigin(req.URL, base) {
		d.applyAuth(req, src)
		req.Header.Del("Accept")
	}

	resp, err := d.client.Do(req)
	if err != nil {
		return nil, "", domain.UpstreamError("download nexus3 asset", err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" {
		_ = resp.Body.Close()
		return nil, "", domain.UpstreamError(fmt.Sprintf("nexus3 download requires a complete response, received HTTP %d", resp.StatusCode), nil)
	}
	body := resp.Body
	if isNexusPackument(asset) {
		body, err = storedNexusPackument(body, asset)
		if err != nil {
			return nil, "", domain.UpstreamError("read Nexus npm packument", err)
		}
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func normalizeNexusFormat(raw string) string {
	format := strings.ToLower(strings.TrimSpace(raw))
	switch format {
	case "swift", "cocoapods", "ansible", "hex":
		return format
	case "r", "cran":
		return "cran"
	case "maven2":
		return "maven"
	case "raw":
		return "raw"
	case "docker":
		return "oci"
	case "npm":
		return "npm"
	case "pypi":
		return "pypi"
	case "nuget":
		return "nuget"
	case "helm":
		return "helm"
	case "rubygems":
		return "rubygems"
	case "apt":
		return "apt"
	case "yum", "rpm":
		return "rpm"
	case "composer":
		return "composer"
	case "huggingface":
		return "huggingface"
	case "cargo":
		return "cargo"
	case "conan":
		return "conan"
	case "go":
		return "go"
	case "alpine", "apk":
		return "alpine"
	case "conda", "terraform", "ohpm", "gitlfs", "pub":
		return strings.ToLower(strings.TrimSpace(raw))
	case "dart":
		return "pub"
	default:
		return ""
	}
}
