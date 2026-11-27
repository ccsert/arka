package helm

import (
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	path := strings.Trim(strings.TrimSpace(remote.Path), "/")
	if path == "index.yaml" || strings.HasPrefix(path, "index.yaml.") {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, _, err := d.ParsePath(path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if strings.HasSuffix(path, ".tgz") {
		return spi.MigrationAssetPlan{}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: clean}, nil
}
