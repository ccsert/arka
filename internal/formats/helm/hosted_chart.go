package helm

import (
	"context"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func legacyChartPath(name, version string) string {
	return "charts/" + name + "-" + version + ".tgz"
}

func (d *Driver) hostedChartMeta(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset) (ChartMeta, error) {
	return d.hostedCharts.Get(ctx, repo.ID.String()+":"+asset.Path+":"+asset.SHA256, func() (ChartMeta, int, error) {
		body, err := spi.OpenMetadataInput(ctx, rt, repo, asset)
		if err != nil {
			return ChartMeta{}, 0, err
		}
		defer body.Close()
		meta, _ := extractChartMeta(io.LimitReader(body, maxChartArchiveBytes), maxChartUnpackedBytes, false)
		return meta, len(meta.Name) + len(meta.Version) + len(meta.Description) + len(meta.AppVersion) + 256, nil
	})
}

func hostedChartAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, route parsedHelmRoute) (domain.Asset, error) {
	paths := []string{route.cleanPath}
	if route.chartName != "" && route.version != "" {
		if legacy := legacyChartPath(route.chartName, route.version); legacy != route.cleanPath {
			paths = append(paths, legacy)
		}
	}
	for _, storedPath := range paths {
		asset, err := rt.HeadAsset(ctx, repo, storedPath)
		if domain.IsCode(err, domain.ErrCodeNotFound) {
			continue
		}
		if err != nil {
			return asset, err
		}
		if storedPath != route.cleanPath || route.chartName != "" && route.filename != "" &&
			(asset.ArtifactID != nil || ambiguousChartFilename(route.filename)) {
			artifact, found, err := hostedChartArtifact(ctx, rt, repo, asset)
			if err != nil {
				return asset, err
			}
			if !found || artifact.Name != route.chartName || artifact.Version != route.version {
				continue
			}
		}
		return asset, nil
	}
	return domain.Asset{}, domain.NotFound("hosted Helm chart not found")
}

func hostedChartArtifact(ctx context.Context, rt spi.Runtime, repo domain.Repository, asset domain.Asset) (domain.Artifact, bool, error) {
	if asset.ArtifactID == nil {
		return domain.Artifact{}, false, nil
	}
	catalog, ok := rt.(interface {
		GetAssetArtifact(context.Context, domain.Repository, domain.Asset) (domain.Artifact, error)
	})
	if !ok {
		return domain.Artifact{}, false, domain.InvalidState("Helm artifact catalog unavailable")
	}
	artifact, err := catalog.GetAssetArtifact(ctx, repo, asset)
	return artifact, err == nil, err
}

func ambiguousChartFilename(filename string) bool {
	filename = strings.TrimSuffix(filename, ".tgz")
	var found bool
	for i := 1; i+1 < len(filename); i++ {
		if filename[i] == '-' && filename[i+1] >= '0' && filename[i+1] <= '9' {
			if found {
				return true
			}
			found = true
		}
	}
	return false
}
