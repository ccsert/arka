package terraform

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type fetchFunc = func(context.Context, domain.Repository, string) (*spi.UpstreamResponse, error)

func archiveOptions(rt spi.Runtime, parsed route) spi.ProxyCacheOptions {
	opts := spi.ProxyCacheOptions{Coordinate: parsed.coordinate}
	opts.Fetch = func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
		if parsed.kind == "modules" {
			info, err := readModule(ctx, rt, repo, parsed)
			if domain.IsCode(err, domain.ErrCodeNotFound) {
				return rt.FetchUpstream(ctx, repo, rel)
			}
			if err != nil {
				return nil, err
			}
			if path.Base(rel) != info.Filename {
				return rt.FetchUpstream(ctx, repo, rel)
			}
			return spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{Reference: info.URL})
		}
		p, _ := providerPlatform(parsed.parts[2], parsed.parts[3], path.Base(rel))
		metadataPath := "v1/" + strings.Join(parsed.parts[:4], "/") + "/download/" + p.OS + "/" + p.Arch
		info, err := readProvider(ctx, rt, repo, metadataPath)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return rt.FetchUpstream(ctx, repo, rel)
		}
		if err != nil {
			return nil, err
		}
		up, err := spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{Reference: info.DownloadURL})
		if err == nil {
			up.ExpectedSHA256 = info.SHA256
		}
		return up, err
	}
	return opts
}

type moduleReference struct {
	URL      string `json:"url"`
	Filename string `json:"filename"`
}

func readModule(ctx context.Context, rt spi.Runtime, repo domain.Repository, parsed route) (moduleReference, error) {
	rel := "v1/" + strings.Join(parsed.parts[:5], "/") + "/download"
	opts := spi.ProxyCacheOptions{Mutable: true, Coordinate: parsed.coordinate, MaxBytes: 64 << 10}
	opts.Fetch = func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
		up, err := spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{})
		if err != nil || up.StatusCode == http.StatusNotFound {
			return up, err
		}
		defer up.Body.Close()
		ref := up.Header.Get("X-Terraform-Get")
		if ref == "" || (up.StatusCode != http.StatusNoContent && up.StatusCode != http.StatusOK) {
			return nil, domain.UpstreamError("upstream module did not provide an archive URL", nil)
		}
		ref = strings.TrimPrefix(strings.TrimPrefix(ref, "http::"), "https::")
		target, err := url.Parse(spi.ResolveUpstreamReference(up.URL, ref))
		if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
			return nil, domain.UpstreamError("invalid upstream module archive URL", err)
		}
		filename := path.Base(target.Path)
		if !spi.ValidPackagePart(filename) || !isModuleArchive(filename) {
			return nil, domain.UpstreamError("upstream module URL must identify a .zip or .tar.gz archive", nil)
		}
		data, err := json.Marshal(moduleReference{URL: target.String(), Filename: filename})
		if err != nil {
			return nil, err
		}
		return &spi.UpstreamResponse{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data)), ContentType: "application/json"}, nil
	}
	_, found, err := spi.ResolveProxyAsset(ctx, rt, repo, rel, opts)
	if err != nil {
		return moduleReference{}, err
	}
	if !found {
		return moduleReference{}, domain.NotFound("upstream module download not found")
	}
	raw, err := spi.ReadStoredPackageMetadata(ctx, rt, repo, rel)
	var info moduleReference
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, domain.UpstreamError("invalid cached module download reference", err)
	}
	return info, nil
}

func readProvider(ctx context.Context, rt spi.Runtime, repo domain.Repository, metadataPath string) (providerDownload, error) {
	var info providerDownload
	raw, err := spi.ReadPackageMetadata(ctx, rt, repo, metadataPath)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(raw, &info); err != nil || info.DownloadURL == "" {
		return info, domain.UpstreamError("invalid upstream provider download metadata", err)
	}
	origin := strings.TrimRight(repo.Upstream.URL, "/") + "/" + metadataPath
	info.DownloadURL = spi.ResolveUpstreamReference(origin, info.DownloadURL)
	if info.SumsURL != "" {
		info.SumsURL = spi.ResolveUpstreamReference(origin, info.SumsURL)
	}
	if info.SignatureURL != "" {
		info.SignatureURL = spi.ResolveUpstreamReference(origin, info.SignatureURL)
	}
	return info, nil
}

func checksumFetch(rt spi.Runtime, parsed route) fetchFunc {
	return func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
		raw, err := spi.ReadPackageMetadata(ctx, rt, repo, "v1/"+strings.Join(parsed.parts[:3], "/")+"/versions")
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			return rt.FetchUpstream(ctx, repo, rel)
		}
		if err != nil {
			return nil, err
		}
		var result versions
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, domain.UpstreamError("invalid upstream provider versions", err)
		}
		for _, v := range result.Versions {
			if v.Version != parsed.parts[3] {
				continue
			}
			for _, p := range v.Platforms {
				if !spi.ValidPackagePart(p.OS) || !spi.ValidPackagePart(p.Arch) {
					continue
				}
				info, err := readProvider(ctx, rt, repo, "v1/"+strings.Join(parsed.parts[:4], "/")+"/download/"+p.OS+"/"+p.Arch)
				if err != nil {
					return nil, err
				}
				ref := info.SumsURL
				if strings.HasSuffix(rel, ".sig") {
					ref = info.SignatureURL
				}
				if ref != "" {
					return spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{Reference: ref})
				}
			}
		}
		return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
}
