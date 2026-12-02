package artifactory

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/migration/sourcehttp"
	"github.com/ccsert/arka/internal/spi"
)

type fileInfo struct {
	URI          string          `json:"uri"`
	Size         json.Number     `json:"size"`
	LastModified *time.Time      `json:"lastModified"`
	Folder       json.RawMessage `json:"folder"`
	SHA2         string          `json:"sha2"`
	SHA256       string          `json:"sha256"`
	SHA1         string          `json:"sha1"`
}

func (d *Driver) ListAssets(ctx context.Context, src domain.MigrationSource, repo, cursor string) (spi.RemoteAssetPage, error) {
	return d.ListAssetsSince(ctx, src, repo, cursor, nil)
}

func (d *Driver) ListAssetsSince(ctx context.Context, src domain.MigrationSource, repo, cursor string, since *time.Time) (spi.RemoteAssetPage, error) {
	if cursor != "" || !sourcehttp.ValidPath(repo) || strings.Contains(repo, "/") {
		return spi.RemoteAssetPage{}, domain.InvalidInput("invalid Artifactory repository or inventory cursor")
	}
	base, _, err := d.ping(ctx, src)
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}
	rows, err := d.repositories(ctx, src, base)
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}
	i := slices.IndexFunc(rows, func(row repository) bool { return row.Key == repo })
	if i < 0 {
		return spi.RemoteAssetPage{}, domain.NotFound("Artifactory repository not found")
	}
	row := rows[i]
	escapedRepo := url.PathEscape(repo)
	if isIvy(row.PackageType) && row.Layout == "" {
		var detail repository
		if _, err := d.read(ctx, src, base+"/api/repositories/"+escapedRepo, "repository settings", &detail); err != nil {
			return spi.RemoteAssetPage{}, err
		}
		row.Layout = detail.Layout
	}
	format := normalizeFormat(row.PackageType, row.Layout)
	if format == "" {
		return spi.RemoteAssetPage{}, domain.InvalidInput("unsupported Artifactory package type")
	}
	var inventory struct {
		Files []fileInfo `json:"files"`
	}
	// Artifactory's deep File List returns a flat inventory in one response.
	resp, err := d.get(ctx, src, d.api, base+"/api/storage/"+escapedRepo+"?list&deep=1&listFolders=0", "application/json")
	if err != nil {
		return spi.RemoteAssetPage{}, err
	}
	if err := sourcehttp.DecodeLimited(resp, "Artifactory file list", &inventory, sourcehttp.DeepInventoryLimit); err != nil {
		return spi.RemoteAssetPage{}, err
	}
	if inventory.Files == nil {
		return spi.RemoteAssetPage{InventoryMissing: true}, domain.UpstreamError("Artifactory file inventory is missing", nil)
	}
	page := spi.RemoteAssetPage{Items: make([]spi.RemoteAsset, 0, len(inventory.Files))}
	var ociPaths map[string]int
	if format == "oci" {
		ociPaths = make(map[string]int)
	}
	for _, f := range inventory.Files {
		path := strings.TrimPrefix(f.URI, "/")
		switch string(f.Folder) {
		case "true", `"true"`:
			continue
		case "", "null", "false", `"false"`:
		default:
			return spi.RemoteAssetPage{}, domain.UpstreamError("invalid Artifactory file inventory folder flag", nil)
		}
		if generatedPath(path, format) || (format != "oci" && !sourcehttp.Includes(since, f.LastModified)) {
			continue
		}
		if !sourcehttp.ValidPath(path) {
			return spi.RemoteAssetPage{}, domain.UpstreamError("invalid Artifactory file inventory entry", nil)
		}
		asset := spi.RemoteAsset{
			Path: path, SourceFormat: format, ModifiedAt: f.LastModified,
			DownloadURL: base + "/" + escapedRepo + "/" + sourcehttp.EscapePath(path),
			SHA256:      strings.ToLower(f.SHA2), SHA1: f.SHA1,
		}
		if asset.SHA256 == "" {
			asset.SHA256 = strings.ToLower(f.SHA256)
		}
		if asset.SHA256 != "" && !sourcehttp.SHA256Hex(asset.SHA256) {
			return spi.RemoteAssetPage{}, domain.UpstreamError("Artifactory listed an invalid SHA-256 checksum", nil)
		}
		if f.Size != "" {
			size, err := f.Size.Int64()
			if err != nil || size < 0 {
				return spi.RemoteAssetPage{}, domain.UpstreamError("Artifactory listed an invalid file size", nil)
			}
			asset.SizeBytes, asset.SizeKnown = size, true
		}
		if format == "oci" {
			if err := addDockerAsset(&page, ociPaths, asset); err != nil {
				return spi.RemoteAssetPage{}, err
			}
			continue
		}
		page.Items = append(page.Items, asset)
	}
	if format == "oci" && since != nil {
		page.Items = slices.DeleteFunc(page.Items, func(a spi.RemoteAsset) bool {
			return !sourcehttp.Includes(since, a.ModifiedAt)
		})
	}
	return page, nil
}

func generatedPath(path, format string) bool {
	for segment := range strings.SplitSeq(path, "/") {
		if segment == ".jfrog" || (format == "npm" && segment == ".npm") ||
			(format == "pypi" && segment == ".pypi") || (format == "rpm" && segment == "repodata") {
			return true
		}
	}
	return false
}

func addDockerAsset(page *spi.RemoteAssetPage, seen map[string]int, asset spi.RemoteAsset) error {
	dir, filename, _ := cutLastSlash(asset.Path)
	index := filename == "list.manifest.json"
	switch {
	case index || filename == "manifest.json":
		image, ref, ok := cutLastSlash(dir)
		if !ok || image == "" {
			return domain.UpstreamError("Artifactory Docker manifest is missing its image and reference", nil)
		}
		if digest, ok := strings.CutPrefix(ref, "sha256__"); ok && sourcehttp.SHA256Hex(digest) {
			ref = "sha256:" + digest
		}
		asset.Path = "v2/" + image + "/manifests/" + ref
	case strings.HasPrefix(filename, "sha256__"):
		digest := strings.TrimPrefix(filename, "sha256__")
		if !sourcehttp.SHA256Hex(digest) || (asset.SHA256 != "" && digest != asset.SHA256) {
			return domain.UpstreamError("Artifactory Docker blob does not match its digest", nil)
		}
		asset.Path, asset.SHA256 = "blobs/"+digest, digest
	default:
		return domain.UpstreamError("unrecognized Artifactory Docker storage entry", nil)
	}
	if i, exists := seen[asset.Path]; exists {
		// Artifactory can retain a single-platform manifest after replacing
		// the tag with a multi-platform index, which takes precedence.
		if index || (strings.HasPrefix(asset.Path, "blobs/") && laterFile(asset, page.Items[i])) {
			page.Items[i] = asset
		}
		return nil
	}
	seen[asset.Path] = len(page.Items)
	page.Items = append(page.Items, asset)
	return nil
}

func laterFile(candidate, current spi.RemoteAsset) bool {
	return current.ModifiedAt != nil && (candidate.ModifiedAt == nil || candidate.ModifiedAt.After(*current.ModifiedAt))
}

func cutLastSlash(p string) (string, string, bool) {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "", p, false
	}
	return p[:i], p[i+1:], true
}

func (d *Driver) DownloadAsset(ctx context.Context, src domain.MigrationSource, asset spi.RemoteAsset) (io.ReadCloser, string, error) {
	base, err := sourcehttp.BaseURL(src.BaseURL)
	if err != nil {
		return nil, "", err
	}
	u, err := sourcehttp.DownloadURL(base, asset.DownloadURL)
	if err != nil {
		return nil, "", err
	}
	resp, err := d.get(ctx, src, d.download, u.String(), "")
	if err != nil {
		return nil, "", err
	}
	if err := sourcehttp.Complete(resp, "Artifactory asset download"); err != nil {
		resp.Body.Close()
		return nil, "", err
	}
	return resp.Body, resp.Header.Get("Content-Type"), nil
}
