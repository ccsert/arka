package core

import (
	"crypto/md5"
	"crypto/sha1"
	"fmt"
	"hash"
	"io"
	"strings"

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
