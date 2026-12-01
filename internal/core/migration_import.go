package core

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Content-addressed primary objects with disjoint keys have no source-order
// dependency. Keep compound, content-derived and mutable paths on the serial
// importer. A small window also bounds open source streams and blob writes.
func contentAddressedWindow(items []spi.RemoteAsset, plans []plannedImport, inventory *migrationPageInventory) int {
	const window = 8
	seen := make(map[string]bool, window)
	for i, r := range items[:min(len(items), window)] {
		p := plans[i].plan
		if plans[i].err != nil || p.SkipGenerated || len(p.DerivedPaths) != 0 || len(r.SHA256) != 64 || !strings.EqualFold(path.Base(p.TargetPath), r.SHA256) || seen[p.TargetPath] {
			return i
		}
		if _, err := hex.DecodeString(r.SHA256); err != nil {
			return i
		}
		if _, found := inventory.lookup(p.TargetPath); found {
			return i
		}
		seen[p.TargetPath] = true
	}
	return min(len(items), window)
}

type migrationImportResult struct {
	asset            domain.Asset
	err              error
	sourceReadFailed bool
}

type migrationSourceReader struct {
	io.Reader
	failed bool
}

func (r *migrationSourceReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF {
		r.failed = true
	}
	return n, err
}

func (k *Kernel) importMigrationAsset(ctx context.Context, sourceDriver spi.MigrationSourceDriver, format spi.FormatDriver, source domain.MigrationSource, target domain.Repository, remote spi.RemoteAsset, targetPath string) migrationImportResult {
	return k.importMigrationAssetWithChecksum(ctx, sourceDriver, format, source, target, remote, targetPath, remoteChecksumKey(remote))
}

func (k *Kernel) importMigrationAssetWithChecksum(ctx context.Context, sourceDriver spi.MigrationSourceDriver, format spi.FormatDriver, source domain.MigrationSource, target domain.Repository, remote spi.RemoteAsset, targetPath string, checksum migrationChecksumKey) migrationImportResult {
	body, contentType, err := sourceDriver.DownloadAsset(ctx, source, remote)
	if err != nil {
		return migrationImportResult{err: fmt.Errorf("download %s: %w", remote.Path, err), sourceReadFailed: true}
	}
	defer body.Close()
	if contentType == "" {
		contentType = remote.ContentType
	}
	var expectedSHA256 string
	if checksum.algorithm == "sha256" {
		expectedSHA256 = checksum.value
	}
	sourceBody := migrationSourceReader{Reader: body}
	asset, err := format.ImportAsset(ctx, k, target, targetPath, contentType, checkedMigrationBody(&sourceBody, checksum), expectedSHA256)
	if err != nil {
		return migrationImportResult{err: fmt.Errorf("import %s: %w", remote.Path, err), sourceReadFailed: sourceBody.failed}
	}
	return migrationImportResult{asset: asset}
}

func (result migrationImportResult) record(job *domain.MigrationJob, index migrationChecksumIndex) {
	if result.err != nil {
		job.FailedCount++
		job.LastError = result.err.Error()
		return
	}
	job.ImportedCount++
	job.BytesTransferred += result.asset.SizeBytes
	if index != nil {
		index.add(result.asset)
	}
}
