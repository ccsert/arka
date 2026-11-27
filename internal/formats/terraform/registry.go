package terraform

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type platform struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

type version struct {
	Version   string     `json:"version"`
	Protocols []string   `json:"protocols,omitempty"`
	Platforms []platform `json:"platforms,omitempty"`
}

type versions struct {
	Versions []version `json:"versions"`
}

type modules struct {
	Modules []versions `json:"modules"`
}

type providerDownload struct {
	Protocols []string `json:"protocols"`
	platform
	Filename     string          `json:"filename"`
	DownloadURL  string          `json:"download_url"`
	SHA256       string          `json:"shasum"`
	SumsURL      string          `json:"shasums_url"`
	SignatureURL string          `json:"shasums_signature_url,omitempty"`
	Keys         json.RawMessage `json:"signing_keys,omitempty"`
}

func providerPlatform(name, version, file string) (platform, bool) {
	suffix, ok := strings.CutPrefix(file, "terraform-provider-"+name+"_"+version+"_")
	os, arch, hasArch := strings.Cut(strings.TrimSuffix(suffix, ".zip"), "_")
	return platform{OS: os, Arch: arch}, ok && hasArch && strings.HasSuffix(file, ".zip") && spi.ValidPackagePart(os) && spi.ValidPackagePart(arch) && !strings.Contains(arch, "_")
}

func providerFile(name, version string, p platform) string {
	return "terraform-provider-" + name + "_" + version + "_" + p.OS + "_" + p.Arch + ".zip"
}

func visitArchives(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, visit func(domain.Asset, route) error) error {
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if !strings.HasPrefix(asset.Path, prefix) {
			return nil
		}
		parsed, err := parseRoute(asset.Path)
		if err != nil || parsed.operation != "asset" {
			return nil
		}
		current, err := spi.CheckDownloadAllowed(ctx, rt, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) || domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return visit(current, parsed)
	})
}

func isMissingMember(req spi.ProtocolRequest, err error) bool {
	return req.Repository.Type == domain.RepoTypeGroup && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden))
}

func serveVersions(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, parsed route) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	merged := map[string]version{}
	add := func(v version) {
		if existing, ok := merged[v.Version]; ok {
			for _, p := range v.Platforms {
				if !slices.Contains(existing.Platforms, p) {
					existing.Platforms = append(existing.Platforms, p)
				}
			}
			merged[v.Version] = existing
			return
		}
		merged[v.Version] = v
	}
	for _, member := range members {
		if member.Type == domain.RepoTypeHosted {
			prefix := strings.Join(parsed.parts[:len(parsed.parts)-1], "/") + "/"
			err := visitArchives(ctx, rt, member, prefix, func(asset domain.Asset, archive route) error {
				item := version{Version: archive.coordinate.Version}
				if archive.kind == "providers" {
					p, _ := providerPlatform(archive.parts[2], item.Version, path.Base(asset.Path))
					item.Protocols, item.Platforms = []string{"5.0"}, []platform{p}
				}
				add(item)
				return nil
			})
			if err != nil {
				return err
			}
			continue
		}
		raw, err := spi.ReadPackageMetadata(ctx, rt, member, req.RelPath)
		if isMissingMember(req, err) {
			continue
		}
		if err != nil {
			return err
		}
		if parsed.kind == "modules" {
			var entries modules
			if err := json.Unmarshal(raw, &entries); err != nil {
				return domain.UpstreamError("invalid upstream module versions", err)
			}
			for _, module := range entries.Modules {
				for _, v := range module.Versions {
					add(v)
				}
			}
		} else {
			var entries versions
			if err := json.Unmarshal(raw, &entries); err != nil {
				return domain.UpstreamError("invalid upstream provider versions", err)
			}
			for _, v := range entries.Versions {
				add(v)
			}
		}
	}
	out := versions{Versions: make([]version, 0, len(merged))}
	for _, v := range merged {
		out.Versions = append(out.Versions, v)
	}
	slices.SortFunc(out.Versions, func(a, b version) int { return strings.Compare(a.Version, b.Version) })
	if parsed.kind == "modules" {
		return spi.ServePackageJSON(w, r, "application/json", modules{Modules: []versions{out}})
	}
	return spi.ServePackageJSON(w, r, "application/json", out)
}

func serveDownload(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, parsed route, root string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	for _, member := range members {
		if parsed.kind == "modules" {
			asset, err := moduleDownload(ctx, rt, member, parsed)
			if domain.IsCode(err, domain.ErrCodeNotFound) || isMissingMember(req, err) {
				continue
			}
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "private, no-cache")
			w.Header().Set("X-Terraform-Get", root+"/"+asset.Path)
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		checksumRoot := root
		if req.Repository.Type == domain.RepoTypeGroup {
			// The selected member owns the checksum set, including any signature.
			checksumRoot = spi.RepositoryURL(req.BaseURL, member)
		}
		info, err := providerDownloadFor(ctx, rt, member, parsed, root, checksumRoot)
		if domain.IsCode(err, domain.ErrCodeNotFound) || isMissingMember(req, err) {
			continue
		}
		if err != nil {
			return err
		}
		return spi.ServePackageJSON(w, r, "application/json", info)
	}
	return domain.NotFound("Terraform archive not found")
}

func moduleDownload(ctx context.Context, rt spi.Runtime, repo domain.Repository, parsed route) (domain.Asset, error) {
	prefix := strings.Join(parsed.parts[:5], "/") + "/"
	if repo.Type == domain.RepoTypeProxy {
		info, err := readModule(ctx, rt, repo, parsed)
		if err != nil {
			return domain.Asset{}, err
		}
		target := prefix + info.Filename
		archive, err := parseRoute(target)
		if err != nil {
			return domain.Asset{}, err
		}
		return spi.ResolvePackageDownload(ctx, rt, repo, target, archiveOptions(rt, archive))
	}
	var found domain.Asset
	err := spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(a domain.Asset) error {
		if found.Path != "" || path.Dir(a.Path)+"/" != prefix || !isModuleArchive(a.Path) {
			return nil
		}
		asset, err := spi.CheckDownloadAllowed(ctx, rt, repo, a.Path)
		if err != nil {
			return err
		}
		found = asset
		return nil
	})
	if err == nil && found.Path == "" {
		err = domain.NotFound("module archive not found")
	}
	return found, err
}

func providerDownloadFor(ctx context.Context, rt spi.Runtime, repo domain.Repository, parsed route, root, checksumRoot string) (providerDownload, error) {
	p := platform{OS: parsed.parts[5], Arch: parsed.parts[6]}
	file := providerFile(parsed.parts[2], parsed.parts[3], p)
	prefix := strings.Join(parsed.parts[:4], "/") + "/"
	archive, err := parseRoute(prefix + file)
	if err != nil {
		return providerDownload{}, err
	}
	asset, err := spi.ResolvePackageDownload(ctx, rt, repo, prefix+file, archiveOptions(rt, archive))
	if err != nil {
		return providerDownload{}, err
	}
	info := providerDownload{Protocols: []string{"5.0"}, platform: p}
	if repo.Type == domain.RepoTypeProxy {
		remote, err := readProvider(ctx, rt, repo, "v1/"+strings.Join(parsed.parts, "/"))
		if err != nil {
			return providerDownload{}, err
		}
		if len(remote.Protocols) > 0 {
			info.Protocols = remote.Protocols
		}
		info.Keys = remote.Keys
		if remote.SignatureURL != "" {
			info.SignatureURL = checksumRoot + "/" + prefix + "SHA256SUMS.sig"
		}
	} else if _, err := spi.CheckDownloadAllowed(ctx, rt, repo, prefix+"SHA256SUMS.sig"); err == nil {
		info.SignatureURL = checksumRoot + "/" + prefix + "SHA256SUMS.sig"
	} else if !domain.IsCode(err, domain.ErrCodeNotFound) {
		return providerDownload{}, err
	}
	if _, err := spi.CheckDownloadAllowed(ctx, rt, repo, prefix+"SHA256SUMS"); err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return providerDownload{}, err
	}
	info.Filename, info.SHA256 = file, asset.SHA256
	info.DownloadURL, info.SumsURL = root+"/"+prefix+file, checksumRoot+"/"+prefix+"SHA256SUMS"
	return info, nil
}

func serveChecksums(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, parsed route) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	prefix := strings.Join(parsed.parts[:4], "/") + "/"
	for _, member := range members {
		opts := spi.ProxyCacheOptions{Coordinate: parsed.coordinate, Mutable: true, MaxBytes: spi.PackageMetadataLimit}
		if member.Type == domain.RepoTypeProxy {
			opts.Fetch = checksumFetch(rt, parsed)
		}
		_, err := spi.ResolvePackageDownload(ctx, rt, member, req.RelPath, opts)
		if err == nil {
			return spi.ServeAsset(w, r, rt, member, req.RelPath, spi.ServeAssetOptions{})
		}
		if !domain.IsCode(err, domain.ErrCodeNotFound) && !isMissingMember(req, err) {
			return err
		}
		if member.Type != domain.RepoTypeHosted || parsed.parts[4] != "SHA256SUMS" {
			continue
		}
		var sums strings.Builder
		err = visitArchives(ctx, rt, member, prefix, func(asset domain.Asset, _ route) error {
			fmt.Fprintf(&sums, "%s  %s\n", asset.SHA256, path.Base(asset.Path))
			return nil
		})
		if err != nil {
			return err
		}
		if sums.Len() > 0 {
			spi.ServePackageData(w, r, "text/plain; charset=utf-8", []byte(sums.String()))
			return nil
		}
	}
	return domain.NotFound("Terraform checksums not found")
}
