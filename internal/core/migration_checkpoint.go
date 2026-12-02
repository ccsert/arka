package core

import (
	"context"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const migrationSincePrefix = "since-v1:"

func migrationCheckpoint(cursor string, since *time.Time) string {
	if since == nil {
		return cursor
	}
	return migrationSincePrefix + since.UTC().Format(time.RFC3339Nano) + "\n" + cursor
}

func splitMigrationCheckpoint(driver spi.MigrationSourceDriver, checkpoint string) (string, *time.Time) {
	if _, ok := driver.(spi.MigrationIncrementalDriver); !ok {
		return checkpoint, nil
	}
	value, ok := strings.CutPrefix(checkpoint, migrationSincePrefix)
	if !ok {
		return checkpoint, nil
	}
	stamp, cursor, ok := strings.Cut(value, "\n")
	since, err := time.Parse(time.RFC3339Nano, stamp)
	if !ok || err != nil {
		return checkpoint, nil
	}
	return cursor, &since
}

func listMigrationAssets(ctx context.Context, driver spi.MigrationSourceDriver, src domain.MigrationSource, repo, cursor string, since *time.Time) (spi.RemoteAssetPage, error) {
	if incremental, ok := driver.(spi.MigrationIncrementalDriver); ok && since != nil {
		return incremental.ListAssetsSince(ctx, src, repo, cursor, since)
	}
	return driver.ListAssets(ctx, src, repo, cursor)
}
