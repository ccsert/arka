package core

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

// Content-addressed primary objects with disjoint keys have no source-order
// dependency. Stop at a compound, mutable, duplicate or already present path;
// that item is processed in source order after the run drains.
func contentAddressedRun(items []spi.RemoteAsset, plans []plannedImport, inventory *migrationPageInventory) int {
	seen := make(map[string]bool)
	for i, r := range items {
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
	return len(items)
}

const migrationBlobConcurrency = 8

// Refill a completed slot immediately, but drain all in-flight work before
// allowing the caller to checkpoint the page or process the next barrier.
// Only the caller accounts results, and it does so in source order.
func parallelMigrationImports(ctx context.Context, n int, run func(int) migrationImportResult) []migrationImportResult {
	results := make([]migrationImportResult, n)
	indices := make(chan int)
	var wg sync.WaitGroup
	for range min(n, migrationBlobConcurrency) {
		wg.Go(func() {
			for i := range indices {
				if ctx.Err() != nil {
					return
				}
				results[i] = run(i)
			}
		})
	}
dispatch:
	for i := range n {
		select {
		case <-ctx.Done():
			break dispatch
		case indices <- i:
		}
	}
	close(indices)
	wg.Wait()
	return results
}

type migrationImportResult struct {
	asset            domain.Asset
	err              error
	sourceReadFailed bool
	copyFailed       bool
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

// Check for EOF as the declared length is reached. Importers can publish as
// soon as they have all the requested bytes, so the final read must check
// for a trailing byte even if the caller never issues another Read.
type migrationSizedReader struct {
	body      io.Reader
	remaining int64
	expected  int64
	path      string
	err       error
	blocker   *MigrationParityBlocker
}

func (r *migrationSizedReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	var n int
	var err error
	if r.remaining > 0 {
		n, err = r.body.Read(p[:min(int64(len(p)), r.remaining)])
		r.remaining -= int64(n)
	}
	if err == io.EOF && r.remaining > 0 {
		err = r.lengthError(fmt.Sprintf("source stream length %d differs from inventory length %d", r.expected-r.remaining, r.expected))
	} else if err == nil && r.remaining == 0 {
		var extra [1]byte
		if _, err = io.ReadFull(r.body, extra[:]); err == nil {
			err = r.lengthError(fmt.Sprintf("source stream exceeds inventory length %d", r.expected))
		}
	}
	r.err = err
	if err != nil && err != io.EOF {
		// io.ReadFull can suppress an error when the requested bytes were
		// delivered. Withhold the last chunk if verification failed.
		return 0, err
	}
	return n, err
}

func (r *migrationSizedReader) lengthError(detail string) MigrationParityBlocker {
	blocker := MigrationParityBlocker{Code: parityByteReadFailed, Count: 1, Path: r.path, Detail: detail}
	r.blocker = &blocker
	return blocker
}

func (k *Kernel) importMigrationAsset(ctx context.Context, sourceDriver spi.MigrationSourceDriver, format spi.FormatDriver, source domain.MigrationSource, sourceRepo string, target domain.Repository, remote spi.RemoteAsset, targetPath string) migrationImportResult {
	copyCtx, copy, err := k.migrationCopyContext(ctx, source, sourceRepo, target, format, remote, targetPath)
	if err != nil {
		return migrationImportResult{err: err, copyFailed: true}
	}
	if copy {
		asset, err := format.ImportAsset(copyCtx, k, target, targetPath, remote.ContentType, migrationNoBody{}, strings.ToLower(remote.SHA256))
		return migrationImportResult{asset: asset, err: err, copyFailed: err != nil}
	}
	return k.importMigrationAssetWithChecksum(ctx, sourceDriver, format, source, target, remote, targetPath, remoteChecksumKey(remote), nil)
}

func (k *Kernel) importMigrationAssetWithChecksum(ctx context.Context, sourceDriver spi.MigrationSourceDriver, format spi.FormatDriver, source domain.MigrationSource, target domain.Repository, remote spi.RemoteAsset, targetPath string, checksum migrationChecksumKey, expectedSize *int64) migrationImportResult {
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
	var verified io.Reader = &sourceBody
	var sized *migrationSizedReader
	if expectedSize != nil {
		sized = &migrationSizedReader{body: verified, remaining: *expectedSize, expected: *expectedSize, path: remote.Path}
		if *expectedSize < 0 {
			return migrationImportResult{err: sized.lengthError("source inventory length is negative")}
		}
		verified = sized
	}
	asset, err := format.ImportAsset(ctx, k, target, targetPath, contentType, checkedMigrationBody(verified, checksum), expectedSHA256)
	if sized != nil && sized.blocker != nil {
		return migrationImportResult{err: *sized.blocker}
	}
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
