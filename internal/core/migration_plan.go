package core

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"fmt"
	"hash"
	"io"
	"strings"
	"sync"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func planMigrationAsset(format spi.FormatDriver, remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	if planner, ok := format.(spi.MigrationImportPlanner); ok {
		return planner.PlanMigrationAsset(remote)
	}
	path, _, err := format.ParsePath(remote.Path)
	return spi.MigrationAssetPlan{TargetPath: path}, err
}

type migrationChecksumKey struct{ algorithm, value string }

func remoteChecksumKey(asset spi.RemoteAsset) migrationChecksumKey {
	algorithm, value, _ := migrationChecksum(asset, domain.Asset{})
	if algorithm == "size" {
		return migrationChecksumKey{}
	}
	return migrationChecksumKey{algorithm, strings.ToLower(value)}
}

// Limit the additional in-memory index to one million inventory rows per migration.
const maxMigrationChecksumAssets = 1_000_000

type migrationChecksumIndex map[migrationChecksumKey][]string

func (index migrationChecksumIndex) add(asset domain.Asset) {
	for _, key := range [...]migrationChecksumKey{
		{"sha256", asset.SHA256}, {"sha1", asset.SHA1}, {"md5", asset.MD5},
	} {
		if key.value != "" {
			key.value = strings.ToLower(key.value)
			index[key] = append(index[key], asset.Path)
		}
	}
}

// checkedMigrationBody verifies legacy checksums before an importer can persist
// the payload. SHA-256 is checked by ImportAsset through PutAsset.
func checkedMigrationBody(body io.Reader, key migrationChecksumKey) io.Reader {
	var digest hash.Hash
	switch key.algorithm {
	case "sha1":
		digest = sha1.New()
	case "md5":
		digest = md5.New()
	default:
		return body
	}
	return &migrationBodyReader{body: body, digest: digest, expected: key}
}

type migrationBodyReader struct {
	body     io.Reader
	digest   hash.Hash
	expected migrationChecksumKey
	atEnd    bool
}

func (r *migrationBodyReader) Read(p []byte) (int, error) {
	if !r.atEnd {
		n, err := r.body.Read(p)
		_, _ = r.digest.Write(p[:n])
		if err != io.EOF {
			return n, err
		}
		r.atEnd = true
		if n > 0 {
			return n, nil
		}
	}
	if actual := fmt.Sprintf("%x", r.digest.Sum(nil)); actual != r.expected.value {
		return 0, domain.ChecksumMismatch("source asset " + r.expected.algorithm + " checksum mismatch")
	}
	return 0, io.EOF
}

type plannedImport struct {
	plan spi.MigrationAssetPlan
	err  error
}

func (k *Kernel) planMigrationPage(ctx context.Context, driver spi.FormatDriver, repo domain.RepoID, remote []spi.RemoteAsset) ([]plannedImport, map[string]domain.Asset, error) {
	plans := make([]plannedImport, len(remote))
	paths := make([]string, 0, len(remote))
	for i, r := range remote {
		p, err := planMigrationAsset(driver, r)
		plans[i] = plannedImport{p, err}
		if err == nil && !p.SkipGenerated && p.TargetPath != "" && remoteChecksumKey(r).value != "" {
			paths = append(paths, p.TargetPath)
		}
	}
	store, ok := k.store.(interface {
		AssetDigestsByPath(context.Context, domain.RepoID, []string) (map[string]domain.Asset, error)
	})
	if !ok || len(paths) == 0 {
		return plans, nil, nil
	}
	digests, err := store.AssetDigestsByPath(ctx, repo, paths)
	return plans, digests, err
}

// Importers may also write companion files that occur later in the source page.
type migrationInventoryKey struct{}
type migrationPageInventory struct {
	mu     sync.Mutex
	repo   domain.RepoID
	assets map[string]domain.Asset
}

func (p *migrationPageInventory) lookup(path string) (domain.Asset, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.assets[path]
	return a, ok
}

func updateMigrationInventory(ctx context.Context, id domain.RepoID, path string, asset *domain.Asset) {
	p, ok := ctx.Value(migrationInventoryKey{}).(*migrationPageInventory)
	if !ok || p.repo != id {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if asset == nil {
		delete(p.assets, path)
	} else {
		p.assets[path] = *asset
	}
}
