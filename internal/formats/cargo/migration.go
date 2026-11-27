package cargo

import "github.com/ccsert/arka/internal/spi"

func (*Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	route, err := parseCargoRoute(remote.Path)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	switch route.kind {
	case routeConfig:
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	case routeSparseIndex:
		return spi.MigrationAssetPlan{TargetPath: "index/" + route.sparsePath}, nil
	default:
		return spi.MigrationAssetPlan{TargetPath: route.cleanPath}, nil
	}
}
