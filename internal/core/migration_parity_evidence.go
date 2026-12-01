package core

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const maxShadowReadBytes = 64 << 20

type MigrationParityCode string

const (
	parityInventoryIncomplete MigrationParityCode = "source_inventory_incomplete"
	parityDigestMissing       MigrationParityCode = "source_digest_missing"
	parityByteReadFailed      MigrationParityCode = "byte_read_failed"
	parityAssetMissing        MigrationParityCode = "target_asset_missing"
	parityDigestMismatch      MigrationParityCode = "checksum_mismatch"
	parityExtraAsset          MigrationParityCode = "extra_target_asset"
)

type MigrationParityBlocker struct {
	Code   MigrationParityCode `json:"code"`
	Count  int64               `json:"count"`
	Path   string              `json:"path,omitempty"`
	Detail string              `json:"detail"`
}

func (b MigrationParityBlocker) Error() string {
	return fmt.Sprintf("%s (%d): %s", b.Code, b.Count, b.Detail)
}

func incompleteMigrationInventory(detail string) MigrationParityBlocker {
	return MigrationParityBlocker{Code: parityInventoryIncomplete, Count: 1, Detail: detail}
}

func (r *VerifyMigrationResult) block(code MigrationParityCode, count int64, path, detail string) {
	for i := range r.Blockers {
		if r.Blockers[i].Code == code {
			r.Blockers[i].Count += count
			return
		}
	}
	r.Blockers = append(r.Blockers, MigrationParityBlocker{Code: code, Count: count, Path: path, Detail: detail})
}

// Reconciliation persists its reason in a text column. A versioned record
// keeps the parity evidence alongside the existing human-readable reason.
func migrationParityReason(blockers ...MigrationParityBlocker) string {
	reasons := make([]string, 0, len(blockers))
	for _, blocker := range blockers {
		reasons = append(reasons, blocker.Error())
	}
	record, _ := json.Marshal(struct {
		Version  int                      `json:"migrationParity"`
		Reason   string                   `json:"reason"`
		Blockers []MigrationParityBlocker `json:"blockers"`
	}{1, strings.Join(reasons, "; "), blockers})
	return string(record)
}

type migrationLiveDigest struct {
	sha256 string
	size   int64
}

func (d migrationLiveDigest) mismatch(other migrationLiveDigest, path string) MigrationChecksumMismatch {
	return MigrationChecksumMismatch{path, "sha256", d.sha256, other.sha256}
}

func readMigrationSourceDigest(ctx context.Context, driver spi.MigrationSourceDriver, source domain.MigrationSource, remote spi.RemoteAsset) (migrationLiveDigest, *MigrationParityBlocker) {
	if remote.SizeBytes > maxShadowReadBytes && remoteChecksumKey(remote).value == "" {
		return migrationLiveDigest{}, &MigrationParityBlocker{
			Code: parityDigestMissing, Count: 1, Path: remote.Path,
			Detail: "source has no supported digest and exceeds the 64 MiB live verification limit",
		}
	}
	body, _, err := driver.DownloadAsset(ctx, source, remote)
	if err != nil {
		return migrationLiveDigest{}, &MigrationParityBlocker{
			Code: parityByteReadFailed, Count: 1, Path: remote.Path, Detail: "could not download source asset",
		}
	}
	digest, reason, tooLarge := readMigrationDigest(body)
	if reason == "" {
		if (remote.SizeKnown || remote.SizeBytes > 0) && digest.size != remote.SizeBytes {
			return migrationLiveDigest{}, &MigrationParityBlocker{
				Code: parityByteReadFailed, Count: 1, Path: remote.Path,
				Detail: fmt.Sprintf("source stream length %d differs from inventory length %d", digest.size, remote.SizeBytes),
			}
		}
		return digest, nil
	}
	code := parityByteReadFailed
	if tooLarge && remoteChecksumKey(remote).value == "" {
		code = parityDigestMissing
	}
	return migrationLiveDigest{}, &MigrationParityBlocker{Code: code, Count: 1, Path: remote.Path, Detail: "source asset: " + reason}
}

func (k *Kernel) readMigrationTargetDigest(ctx context.Context, target domain.Repository, path string, expected domain.Asset) (migrationLiveDigest, *MigrationParityBlocker) {
	asset, body, err := k.GetAsset(spi.WithInternalAssetRead(ctx), target, path)
	if err != nil {
		return migrationLiveDigest{}, &MigrationParityBlocker{
			Code: parityByteReadFailed, Count: 1, Path: path, Detail: "could not open target asset",
		}
	}
	if asset.ID != expected.ID || asset.SHA256 != expected.SHA256 || asset.SizeBytes != expected.SizeBytes {
		_ = body.Close()
		return migrationLiveDigest{}, &MigrationParityBlocker{
			Code: parityByteReadFailed, Count: 1, Path: path, Detail: "target asset changed during verification",
		}
	}
	digest, reason, _ := readMigrationDigest(body)
	if reason != "" {
		return migrationLiveDigest{}, &MigrationParityBlocker{
			Code: parityByteReadFailed, Count: 1, Path: path, Detail: "target asset: " + reason,
		}
	}
	if digest.size != asset.SizeBytes || !strings.EqualFold(digest.sha256, asset.SHA256) {
		return migrationLiveDigest{}, &MigrationParityBlocker{
			Code: parityByteReadFailed, Count: 1, Path: path, Detail: "target stream checksum or length differs from its blob record",
		}
	}
	return digest, nil
}

func readMigrationDigest(body io.ReadCloser) (migrationLiveDigest, string, bool) {
	defer body.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(body, maxShadowReadBytes+1))
	if err != nil {
		return migrationLiveDigest{}, "could not read the stream", false
	}
	if size > maxShadowReadBytes {
		return migrationLiveDigest{}, "exceeds the 64 MiB live verification limit", true
	}
	return migrationLiveDigest{sha256: hex.EncodeToString(hash.Sum(nil)), size: size}, "", false
}

func migrationChecksum(remote spi.RemoteAsset, local domain.Asset) (algorithm, want, got string) {
	switch {
	case validMigrationDigest(remote.SHA256, sha256.Size):
		return "sha256", remote.SHA256, local.SHA256
	case validMigrationDigest(remote.SHA1, sha1.Size):
		return "sha1", remote.SHA1, local.SHA1
	case validMigrationDigest(remote.MD5, md5.Size):
		return "md5", remote.MD5, local.MD5
	default:
		return "", "", ""
	}
}

func validMigrationDigest(value string, size int) bool {
	if len(value) != size*2 {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(value))
	return err == nil
}

// Size supplements a supported checksum when the source reports it.
func compareMigrationChecksum(remote spi.RemoteAsset, local domain.Asset, path string) (MigrationChecksumMismatch, bool) {
	algorithm, want, got := migrationChecksum(remote, local)
	if algorithm == "" || !strings.EqualFold(want, got) {
		return MigrationChecksumMismatch{path, algorithm, want, got}, false
	}
	if (remote.SizeKnown || remote.SizeBytes > 0) && remote.SizeBytes != local.SizeBytes {
		return MigrationChecksumMismatch{path, "size", strconv.FormatInt(remote.SizeBytes, 10), strconv.FormatInt(local.SizeBytes, 10)}, false
	}
	return MigrationChecksumMismatch{}, true
}
