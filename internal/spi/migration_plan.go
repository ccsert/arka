package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// MigrationAssetPlan describes how a source asset maps to a repository's stored layout.
type MigrationAssetPlan struct {
	SkipGenerated bool
	TargetPath    string
	// CopyVerifiedBlob allows the ordinary migration to supply bytes through
	// its storage layer. The format must not read the payload or generate aliases.
	CopyVerifiedBlob bool
	// DerivedPaths are companion files produced from this asset. Verification asks
	// for these using the matched asset's canonical path and checksums.
	DerivedPaths []string
	// DigestAliases must resolve to the same bytes as the primary asset.
	DigestAliases []string
}

type MigrationImportPlanner interface {
	PlanMigrationAsset(remote RemoteAsset) (MigrationAssetPlan, error)
}

type MigrationPreflightReport struct {
	Reachable                  bool
	Server                     string
	Version                    string
	RepositoriesReadable       bool
	RepositorySettingsReadable bool
	SecurityAPIReadable        bool
	HostedCount                int
	ProxyCount                 int
	GroupCount                 int
	OtherTypeCount             int
	SupportedCount             int
	UnsupportedCount           int
	Warnings                   []string
	Repositories               []RemoteRepository
}

type MigrationPreflightDriver interface {
	Preflight(ctx context.Context, src domain.MigrationSource) (MigrationPreflightReport, error)
}

type migrationReindexKey struct{}

// WithMigrationReindex tells a reindexer that imported source metadata must be preserved.
func WithMigrationReindex(ctx context.Context) context.Context {
	return context.WithValue(ctx, migrationReindexKey{}, true)
}

func IsMigrationReindex(ctx context.Context) bool {
	return ctx.Value(migrationReindexKey{}) == true
}
