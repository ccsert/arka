package conda

import (
	"compress/bzip2"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type repoData struct {
	Info struct {
		Subdir string `json:"subdir"`
	} `json:"info"`
	Packages map[string]packageInfo `json:"packages"`
	Conda    map[string]packageInfo `json:"packages.conda"`
	Removed  []string               `json:"removed"`
	Version  int                    `json:"repodata_version"`
}

type channelPackage struct {
	Version string   `json:"version"`
	Subdirs []string `json:"subdirs"`
}

type channelData struct {
	Packages map[string]channelPackage `json:"packages"`
	Subdirs  []string                  `json:"subdirs"`
	Version  int                       `json:"channeldata_version"`
}

func packages(ctx context.Context, rt spi.Runtime, repo domain.Repository, prefix string, visit func(string, packageInfo) error) error {
	return spi.WalkRepositoryAssets(ctx, rt, repo.ID, prefix, func(asset domain.Asset) error {
		if !strings.HasPrefix(asset.Path, prefix) || archiveSuffix(asset.Path) == "" {
			return nil
		}
		current, body, err := spi.ReadAssetGuarded(ctx, rt, repo, asset.Path)
		if domain.IsCode(err, domain.ErrCodeForbidden) || domain.IsCode(err, domain.ErrCodeQuarantined) || domain.IsCode(err, domain.ErrCodeNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		defer body.Close()
		pkg, err := storedPackageInfo(body, current.Path)
		if err != nil {
			return err
		}
		pkg.SHA256, pkg.MD5, pkg.Size = current.SHA256, current.MD5, current.SizeBytes
		return visit(current.Path, pkg)
	})
}

func storedPackageInfo(body io.Reader, rel string) (packageInfo, error) {
	if strings.HasSuffix(rel, ".tar.bz2") {
		pkg, err := tarIndex(bzip2.NewReader(body))
		if err != nil {
			return pkg, err
		}
		return validateIndex(pkg, rel)
	}
	file, size, cleanup, err := spi.SpoolPackage(body, maxPackage)
	if err != nil {
		return packageInfo{}, err
	}
	defer cleanup()
	return readIndex(file, size, rel)
}

func (*Driver) ReindexRepository(ctx context.Context, rt spi.Runtime, repo domain.Repository) (spi.ReindexResult, error) {
	var count int64
	err := packages(ctx, rt, repo, "", func(string, packageInfo) error { count++; return nil })
	return spi.ReindexResult{ArtifactsIndexed: count, Detail: "Conda indexes are built from the current package set"}, err
}

func serveMetadata(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string) error {
	ctx := r.Context()
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return err
	}
	if rel == "channeldata.json" {
		return serveChannelData(w, r, req, rt, members, rel)
	}
	subdir, _, _ := strings.Cut(rel, "/")
	out := repoData{Packages: map[string]packageInfo{}, Conda: map[string]packageInfo{}, Removed: []string{}, Version: 1}
	out.Info.Subdir = subdir
	merge := func(file string, pkg packageInfo) {
		target := out.Packages
		if archiveSuffix(file) == ".conda" {
			target = out.Conda
		}
		if _, exists := target[file]; !exists {
			target[file] = pkg
		}
	}
	for _, member := range members {
		if member.Type == domain.RepoTypeHosted {
			err := packages(ctx, rt, member, subdir+"/", func(rel string, pkg packageInfo) error {
				_, file, _ := strings.Cut(rel, "/")
				merge(file, pkg)
				return nil
			})
			if err != nil {
				return err
			}
			continue
		}
		data, err := spi.ReadPackageMetadata(ctx, rt, member, rel)
		if req.Repository.Type == domain.RepoTypeGroup && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden)) {
			continue
		}
		if err != nil {
			return err
		}
		var upstream repoData
		if err := json.Unmarshal(data, &upstream); err != nil {
			return domain.UpstreamError("invalid upstream Conda repodata", err)
		}
		for file, pkg := range upstream.Packages {
			if err := mergeVisible(ctx, rt, member, subdir, file, pkg, merge); err != nil {
				return err
			}
		}
		for file, pkg := range upstream.Conda {
			if err := mergeVisible(ctx, rt, member, subdir, file, pkg, merge); err != nil {
				return err
			}
		}
	}
	return spi.ServePackageJSON(w, r, "application/json", out)
}

func mergeVisible(ctx context.Context, rt spi.Runtime, repo domain.Repository, subdir, file string, pkg packageInfo, merge func(string, packageInfo)) error {
	if !spi.ValidPackagePart(file) || archiveSuffix(file) == "" {
		return nil
	}
	visible, err := spi.PackageIndexVisible(ctx, rt, repo, subdir+"/"+file)
	if visible {
		merge(file, pkg)
	}
	return err
}

func serveChannelData(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, members []domain.Repository, rel string) error {
	ctx := r.Context()
	out := channelData{Packages: map[string]channelPackage{}, Version: 1}
	subdirs := map[string]bool{}
	merge := func(name string, pkg channelPackage) {
		for _, subdir := range pkg.Subdirs {
			subdirs[subdir] = true
		}
		if prior, ok := out.Packages[name]; ok {
			prior.Subdirs = append(prior.Subdirs, pkg.Subdirs...)
			slices.Sort(prior.Subdirs)
			prior.Subdirs = slices.Compact(prior.Subdirs)
			out.Packages[name] = prior
			return
		}
		out.Packages[name] = pkg
	}
	for _, member := range members {
		if member.Type == domain.RepoTypeHosted {
			if err := packages(ctx, rt, member, "", func(_ string, pkg packageInfo) error {
				merge(pkg.Name, channelPackage{Version: pkg.Version, Subdirs: []string{pkg.Subdir}})
				return nil
			}); err != nil {
				return err
			}
			continue
		}
		raw, err := spi.ReadPackageMetadata(ctx, rt, member, rel)
		if req.Repository.Type == domain.RepoTypeGroup && (domain.IsCode(err, domain.ErrCodeNotFound) || domain.IsCode(err, domain.ErrCodeForbidden)) {
			continue
		}
		if err != nil {
			return err
		}
		var upstream channelData
		if err := json.Unmarshal(raw, &upstream); err != nil {
			return domain.UpstreamError("invalid upstream Conda channeldata", err)
		}
		for _, subdir := range upstream.Subdirs {
			subdirs[subdir] = true
		}
		for name, pkg := range upstream.Packages {
			merge(name, pkg)
		}
	}
	out.Subdirs = slices.Sorted(maps.Keys(subdirs))
	return spi.ServePackageJSON(w, r, "application/json", out)
}
