package npm

import (
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	path := strings.Trim(strings.TrimSpace(remote.Path), "/")
	clean, _, err := d.ParsePath(path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if isBarePackageSegs(strings.Split(clean, "/")) {
		clean += "/packument.json"
	}
	return spi.MigrationAssetPlan{TargetPath: clean}, nil
}
