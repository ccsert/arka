package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const migrationCopyMaxBytes = 5_000_000_000

var copySHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

type MigrationCopyInventory struct {
	source domain.MigrationSourceID
	target domain.RepoID
	repo   string
	store  string
	items  map[string]spi.MigrationObjectCopy
}

type migrationCopyFile struct {
	SourceID       string               `json:"sourceId"`
	TargetRepoID   string               `json:"targetRepoId"`
	SourceRepo     string               `json:"sourceRepo"`
	TargetIdentity string               `json:"targetIdentity"`
	SourceBucket   string               `json:"sourceBucket"`
	Objects        []migrationCopyEntry `json:"objects"`
}

type migrationCopyEntry struct {
	Path      string `json:"path"`
	ObjectKey string `json:"objectKey"`
	VersionID string `json:"versionId,omitempty"`
	ETag      string `json:"etag,omitempty"`
	SHA256    string `json:"sha256"`
	Size      *int64 `json:"size"`
}

// LoadMigrationCopyInventory loads an optional operator-owned inventory, never
// a file named by a remote source or API request.
func LoadMigrationCopyInventory(r io.Reader) (*MigrationCopyInventory, error) {
	const maxBytes = 32 << 20
	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil || len(raw) > maxBytes {
		return nil, fmt.Errorf("cannot read migration copy inventory (maximum 32 MiB)")
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var f migrationCopyFile
	if err := decoder.Decode(&f); err != nil {
		return nil, fmt.Errorf("invalid migration copy inventory: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return nil, fmt.Errorf("migration copy inventory has trailing data")
	}
	source, e1 := domain.ParseMigrationSourceID(f.SourceID)
	target, e2 := domain.ParseRepoID(f.TargetRepoID)
	if e1 != nil || e2 != nil || source.IsZero() || target.IsZero() || f.SourceRepo == "" ||
		f.TargetIdentity == "" || f.SourceBucket == "" || len(f.Objects) == 0 {
		return nil, fmt.Errorf("migration copy inventory requires explicit source, target, backend and objects")
	}
	inv := &MigrationCopyInventory{source: source, target: target, repo: f.SourceRepo, store: f.TargetIdentity,
		items: make(map[string]spi.MigrationObjectCopy, len(f.Objects))}
	for i, e := range f.Objects {
		if e.Path == "" || e.ObjectKey == "" || e.Size == nil || *e.Size < 0 || *e.Size > migrationCopyMaxBytes ||
			!copySHA256.MatchString(e.SHA256) || (e.ETag == "" && (e.VersionID == "" || e.VersionID == "null")) {
			return nil, fmt.Errorf("invalid migration copy entry %d", i+1)
		}
		if _, exists := inv.items[e.Path]; exists {
			return nil, fmt.Errorf("duplicate migration copy entry %d", i+1)
		}
		inv.items[e.Path] = spi.MigrationObjectCopy{Bucket: f.SourceBucket, Key: e.ObjectKey, Size: *e.Size,
			SHA256: e.SHA256, ETag: e.ETag, VersionID: e.VersionID}
	}
	return inv, nil
}

type migrationCopyKey struct{}

type migrationCopyRequest struct {
	object   spi.MigrationObjectCopy
	identity string
	path     string
	repo     domain.RepoID
}

type migrationNoBody struct{}

func (migrationNoBody) Read([]byte) (int, error) {
	return 0, domain.InvalidState("this format requires a streamed migration")
}

func (k *Kernel) migrationCopyContext(ctx context.Context, src domain.MigrationSource, repo string, target domain.Repository,
	format spi.FormatDriver, remote spi.RemoteAsset, targetPath string) (context.Context, bool, error) {
	inv := k.migrationCopyInventory
	if inv == nil || inv.source != src.ID || inv.repo != repo || inv.target != target.ID {
		return ctx, false, nil
	}
	hint, ok := inv.items[remote.Path]
	if !ok {
		return ctx, false, nil
	}
	// A source-controlled response must never select a different object or
	// publish a mutable/compound entry through the copy path.
	planDriver, ok := format.(spi.MigrationImportPlanner)
	if !ok || !remote.SizeKnown || remote.SHA256 == "" || target.QuotaBytes != 0 {
		return ctx, false, nil
	}
	p, err := planDriver.PlanMigrationAsset(remote)
	if err != nil || p.TargetPath != targetPath || !p.CopyVerifiedBlob || p.SkipGenerated || len(p.DerivedPaths) != 0 || len(p.DigestAliases) != 0 {
		return ctx, false, nil
	}
	if !strings.EqualFold(remote.SHA256, hint.SHA256) || remote.SizeBytes != hint.Size || path.Base(targetPath) != hint.SHA256 {
		return ctx, false, domain.ChecksumMismatch("source listing no longer matches the operator migration copy inventory")
	}
	if _, ok := k.store.(spi.BlobWriteStore); !ok {
		return ctx, false, nil
	}
	bs, err := k.blobStoreForPool(ctx, target.PoolID)
	if err != nil {
		return ctx, false, err
	}
	copier, ok := bs.(spi.VerifiedMigrationBlobCopier)
	if !ok || copier.MigrationCopyIdentity() != inv.store {
		return ctx, false, nil
	}
	return context.WithValue(ctx, migrationCopyKey{}, migrationCopyRequest{object: hint, identity: inv.store, path: targetPath, repo: target.ID}), true, nil
}

type migrationKeyedCopyStore struct {
	spi.BlobStore
	copier spi.VerifiedMigrationBlobCopier
	object spi.MigrationObjectCopy
}

func (s migrationKeyedCopyStore) PutWithKey(ctx context.Context, _ io.Reader, prepare func(spi.BlobDigest) (string, error)) (spi.BlobDigest, error) {
	expected := spi.BlobDigest{SHA256: s.object.SHA256, SizeBytes: s.object.Size}
	key, err := prepare(expected)
	if err != nil || key == "" {
		return expected, err
	}
	actual, err := s.copier.CopyVerifiedMigrationBlob(ctx, s.object, key)
	if err == nil && (actual.SHA256 != expected.SHA256 || actual.SizeBytes != expected.SizeBytes) {
		return spi.BlobDigest{}, domain.ChecksumMismatch("copied content does not match migration inventory")
	}
	return actual, err
}
