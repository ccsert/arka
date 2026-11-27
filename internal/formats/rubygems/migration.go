package rubygems

import (
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	path := strings.Trim(strings.TrimSpace(remote.Path), "/")
	if isMigrationIndex(path) {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	clean, _, err := d.ParsePath(path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if strings.HasSuffix(path, ".gem") {
		return spi.MigrationAssetPlan{}, nil
	}
	return spi.MigrationAssetPlan{TargetPath: clean}, nil
}

func isMigrationIndex(path string) bool {
	switch path {
	case "specs.4.8.gz", "latest_specs.4.8.gz", "prerelease_specs.4.8.gz", "versions", "names", "Marshal.4.8":
		return true
	}
	return strings.HasPrefix(path, "info/") || strings.HasPrefix(path, "quick/Marshal.4.8/")
}
