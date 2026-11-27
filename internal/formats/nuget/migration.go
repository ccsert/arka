package nuget

import (
	"path"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	name := strings.Trim(strings.TrimSpace(remote.Path), "/")
	ext := strings.ToLower(path.Ext(name))
	if ext != ".nupkg" && ext != ".nuspec" {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	canonical, coord, err := d.ParsePath(name)
	plan := spi.MigrationAssetPlan{}
	if err == nil && ext == ".nupkg" && coord != nil && canonical == name {
		plan.DerivedPaths = []string{flatNuspecPath(coord.Name, coord.Version)}
	}
	return plan, err
}
