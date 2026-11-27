package rpm

import (
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	path := strings.Trim(strings.TrimSpace(remote.Path), "/")
	if path == "repodata" || strings.HasPrefix(path, "repodata/") || strings.Contains(path, "/repodata/") {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, _, err := d.ParsePath(path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if strings.HasSuffix(path, ".rpm") {
		return spi.MigrationAssetPlan{}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: clean}, nil
}
