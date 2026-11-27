package maven

import (
	"path"

	"github.com/ccsert/arka/internal/spi"
)

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	clean, coordinate, err := d.ParsePath(remote.Path)
	plan := spi.MigrationAssetPlan{TargetPath: clean}
	if err == nil && coordinate != nil {
		metadata := path.Dir(path.Dir(clean)) + "/maven-metadata.xml"
		plan.DerivedPaths = []string{metadata, metadata + ".md5", metadata + ".sha1", metadata + ".sha256"}
	}
	return plan, err
}
